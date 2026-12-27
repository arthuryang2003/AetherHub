package core

import (
	"bytes"
	"crypto/sha256"
	"debug/pe"
	"encoding/asn1"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

const windowsDownloadFilename = "aether-node-windows-amd64.exe"

var (
	windowsReleaseVersion  = regexp.MustCompile(`^(0|[1-9][0-9]{0,3})\.(0|[1-9][0-9]{0,3})\.(0|[1-9][0-9]{0,3})$`)
	windowsTermsVersion    = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,63}$`)
	windowsReleaseDigest   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	windowsNonfinalVersion = regexp.MustCompile(`(?:^|[.-])(?:draft|internal|fixture|test)[0-9]*(?:[.-]|$)`)
	windowsNonfinalTerms   = regexp.MustCompile(`(?m)not approved for (?:public )?(?:release|distribution|publication)|not for (?:public )?(?:release|distribution|publication)|internal[ -]only|for internal (?:use|testing)|internal (?:test|terms)|working draft|draft terms|terms draft|\(draft\)|\[draft\]|^[ \t#*_]*(?:draft|internal)[ \t#*_.:—-]*\r?$|\[release approval required\]|未批准发布|禁止公开分发|内部测试条款|条款草案|仅供内部`)
)

type windowsReleaseManifest struct {
	Schema       int    `json:"schema"`
	Version      string `json:"version"`
	Profile      string `json:"profile"`
	TermsVersion string `json:"terms_version"`
	TermsSHA256  string `json:"terms_sha256"`
	SHA256       string `json:"sha256"`
	Size         int64  `json:"size_bytes"`
}

func releaseSHA(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// encoding/json's default struct decoder accepts case-folded aliases and
// overwrites repeated fields. Consume each exact key once before decoding.
func decodeWindowsReleaseManifest(raw []byte, m *windowsReleaseManifest) bool {
	return decodeWindowsReleaseFields(raw, m, nil)
}

func decodeWindowsReleaseFields(raw []byte, m *windowsReleaseManifest, extra map[string]any) bool {
	if !utf8.Valid(raw) {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return false
	}
	fields := map[string]any{
		"schema": &m.Schema, "version": &m.Version, "profile": &m.Profile,
		"terms_version": &m.TermsVersion, "terms_sha256": &m.TermsSHA256,
		"sha256": &m.SHA256, "size_bytes": &m.Size,
	}
	for name, field := range extra {
		fields[name] = field
	}
	for dec.More() {
		start := dec.InputOffset()
		tok, err := dec.Token()
		key, ok := tok.(string)
		value, found := fields[key]
		if err != nil || !ok || !found || bytes.IndexByte(raw[start:dec.InputOffset()], '\\') >= 0 {
			return false
		}
		delete(fields, key)
		var field json.RawMessage
		if dec.Decode(&field) != nil || bytes.Equal(field, []byte("null")) || json.Unmarshal(field, value) != nil {
			return false
		}
	}
	tok, err := dec.Token()
	return len(fields) == 0 && err == nil && tok == json.Delim('}') && errors.Is(dec.Decode(new(any)), io.EOF)
}

func finalWindowsReleaseTerms(raw []byte) bool {
	return utf8.Valid(raw) && strings.TrimSpace(string(raw)) != "" &&
		bytes.IndexFunc(raw, func(r rune) bool { return r < 32 && r != '\n' && r != '\r' && r != '\t' }) < 0 &&
		!windowsNonfinalTerms.MatchString(strings.ToLower(string(raw)))
}

// Public distribution accepts only a separately approved manifest pin, an EXE,
// and the exact final terms. The legacy ZIP reader is not used here.
func loadApprovedWindowsRelease(root, approval string) (map[string]nodeArtifact, error) {
	if root == "" && approval == "" {
		return nil, nil
	}
	if !filepath.IsAbs(root) || !windowsReleaseDigest.MatchString(approval) {
		return nil, errors.New("approved Windows release needs absolute path and exact manifest pin")
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 3 || entries[0].Name() != windowsDownloadFilename ||
		entries[1].Name() != "manifest.json" || entries[2].Name() != "windows-terms.txt" {
		return nil, errors.New("unexpected Windows release directory inventory")
	}
	raw, err := readNodeArtifact(root, "manifest.json", 8192)
	if err != nil || releaseSHA(raw) != approval {
		return nil, errors.New("Windows release manifest not approved")
	}
	var m windowsReleaseManifest
	if !decodeWindowsReleaseManifest(raw, &m) || m.Schema != 2 ||
		!windowsReleaseVersion.MatchString(m.Version) || !windowsTermsVersion.MatchString(m.TermsVersion) ||
		windowsNonfinalVersion.MatchString(m.TermsVersion) ||
		(m.Profile != "base" && m.Profile != "cuda") || !windowsReleaseDigest.MatchString(m.SHA256) ||
		!windowsReleaseDigest.MatchString(m.TermsSHA256) || m.Size < 1 || m.Size > nodeArtifactLimit {
		return nil, errors.New("invalid approved Windows release manifest")
	}
	terms, err := readNodeArtifact(root, "windows-terms.txt", 32*1024)
	if err != nil || !finalWindowsReleaseTerms(terms) || releaseSHA(terms) != m.TermsSHA256 {
		return nil, errors.New("Windows release terms are invalid or changed")
	}
	installer, err := readNodeArtifact(root, windowsDownloadFilename, nodeArtifactLimit)
	if err != nil || int64(len(installer)) != m.Size || releaseSHA(installer) != m.SHA256 || !isWindowsAMD64Installer(installer) {
		return nil, errors.New("Windows release installer failed exact verification")
	}
	return map[string]nodeArtifact{"windows": {
		View: nodeDownloadView{Platform: "windows", Arch: "amd64", Version: m.Version,
			URL: "/api/node/downloads/windows", SHA256: m.SHA256, Size: m.Size,
			TermsVersion: m.TermsVersion, TermsSHA256: m.TermsSHA256, ManifestSHA256: approval, Profile: m.Profile},
		content: installer, terms: terms, embeddedCertificateTable: hasWindowsCertificateTable(installer),
	}}, nil
}

// Check that the pinned installer has an embedded PKCS #7 certificate table.
// The independent release approval verifies the actual signer and timestamp.
func hasWindowsCertificateTable(raw []byte) bool {
	file, err := pe.NewFile(bytes.NewReader(raw))
	if err != nil {
		return false
	}
	defer file.Close()
	header, ok := file.OptionalHeader.(*pe.OptionalHeader64)
	const securityDirectory = 4
	if !ok || header.NumberOfRvaAndSizes <= securityDirectory {
		return false
	}
	dir := header.DataDirectory[securityDirectory]
	start, size := uint64(dir.VirtualAddress), uint64(dir.Size)
	if size < 8 || start%8 != 0 || start < uint64(header.SizeOfHeaders) || start+size > uint64(len(raw)) {
		return false
	}
	for _, section := range file.Sections {
		if section.Size > 0 && start < uint64(section.Offset)+uint64(section.Size) {
			return false
		}
	}
	table := raw[start : start+size]
	found := false
	for len(table) > 0 {
		if len(table) < 8 {
			return false
		}
		length := uint64(binary.LittleEndian.Uint32(table[:4]))
		padded := (length + 7) &^ 7
		if length < 8 || padded > uint64(len(table)) || len(bytes.Trim(table[length:padded], "\x00")) != 0 {
			return false
		}
		const winCertRevision2, winCertPKCSSignedData = 0x0200, 0x0002
		if binary.LittleEndian.Uint16(table[4:6]) == winCertRevision2 &&
			binary.LittleEndian.Uint16(table[6:8]) == winCertPKCSSignedData {
			var info struct {
				Type asn1.ObjectIdentifier
				Data asn1.RawValue
			}
			signedData := asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 2}
			rest, err := asn1.Unmarshal(table[8:length], &info)
			if err != nil || !info.Type.Equal(signedData) || info.Data.Class != asn1.ClassContextSpecific ||
				info.Data.Tag != 0 || !info.Data.IsCompound || len(info.Data.Bytes) == 0 ||
				len(rest) > 7 || len(bytes.Trim(rest, "\x00")) != 0 {
				return false
			}
			var payload asn1.RawValue
			rest, err = asn1.Unmarshal(info.Data.Bytes, &payload)
			if err != nil || len(rest) != 0 || payload.Class != asn1.ClassUniversal ||
				payload.Tag != asn1.TagSequence || !payload.IsCompound || len(payload.Bytes) == 0 {
				return false
			}
			found = true
		}
		table = table[padded:]
	}
	return found
}

// Structural gate only: the entry point must have nonempty on-disk backing in
// exactly one executable code section. This cannot establish signature or trust.
func isWindowsAMD64Installer(raw []byte) bool {
	if len(raw) < 64 || raw[0] != 'M' || raw[1] != 'Z' {
		return false
	}
	u16 := func(at uint64) uint16 { return binary.LittleEndian.Uint16(raw[at:]) }
	u32 := func(at uint64) uint64 { return uint64(binary.LittleEndian.Uint32(raw[at:])) }
	length := uint64(len(raw))
	nt := u32(60)
	if nt < 64 || nt+24 > length || string(raw[nt:nt+4]) != "PE\x00\x00" {
		return false
	}
	count := uint64(u16(nt + 6))
	optional, flags := uint64(u16(nt+20)), u16(nt+22)
	opt := nt + 24
	table := opt + optional
	end := table + count*40
	if u16(nt+4) != 0x8664 || count < 1 || count > 96 || flags&2 == 0 || flags&0x2000 != 0 ||
		optional < 112 || end > length || u16(opt) != 0x20b || u16(opt+68) != 2 || u32(opt+108) > (optional-112)/8 {
		return false
	}
	entry, image, headers := u32(opt+16), u32(opt+56), u32(opt+60)
	if headers < end || headers > length || entry < headers || entry >= image {
		return false
	}
	backing := 0
	for offset := table; offset < end; offset += 40 {
		vsize, addr, size, start := u32(offset+8), u32(offset+12), u32(offset+16), u32(offset+20)
		if size != 0 && (start < headers || start+size > length) {
			return false
		}
		if entry >= addr && entry < addr+max(vsize, size) {
			delta := entry - addr
			if u32(offset+36)&0x20000020 != 0x20000020 || delta >= size ||
				(vsize != 0 && delta >= vsize) || bytes.Count(raw[start+delta:start+size], []byte{0}) == int(size-delta) {
				return false
			}
			backing++
		}
	}
	return backing == 1
}
