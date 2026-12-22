package core

import (
	"bytes"
	"crypto/sha256"
	"debug/pe"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

const windowsDownloadFilename = "aether-node-windows-amd64.exe"

var (
	windowsReleaseVersion = regexp.MustCompile(`^(0|[1-9][0-9]{0,3})\.(0|[1-9][0-9]{0,3})\.(0|[1-9][0-9]{0,3})$`)
	windowsTermsVersion   = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,63}$`)
	windowsReleaseDigest  = regexp.MustCompile(`^[0-9a-f]{64}$`)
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

// Public distribution accepts only a separately approved manifest pin, an EXE,
// and the exact final terms. The legacy ZIP reader is not used here.
func loadApprovedWindowsRelease(root, approval string) (map[string]nodeArtifact, error) {
	if root == "" && approval == "" {
		return nil, nil
	}
	if !filepath.IsAbs(root) || !windowsReleaseDigest.MatchString(approval) {
		return nil, errors.New("approved Windows release needs absolute path and exact manifest pin")
	}
	raw, err := readNodeArtifact(root, "manifest.json", 8192)
	if err != nil || releaseSHA(raw) != approval {
		return nil, errors.New("Windows release manifest not approved")
	}
	var m windowsReleaseManifest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&m) != nil || !errors.Is(dec.Decode(new(any)), io.EOF) || m.Schema != 2 ||
		!windowsReleaseVersion.MatchString(m.Version) || !windowsTermsVersion.MatchString(m.TermsVersion) ||
		(m.Profile != "base" && m.Profile != "cuda") || !windowsReleaseDigest.MatchString(m.SHA256) ||
		!windowsReleaseDigest.MatchString(m.TermsSHA256) || m.Size < 1 || m.Size > nodeArtifactLimit {
		return nil, errors.New("invalid approved Windows release manifest")
	}
	terms, err := readNodeArtifact(root, "windows-terms.txt", 32*1024)
	if err != nil || len(terms) == 0 || !utf8.Valid(terms) || bytes.IndexByte(terms, 0) >= 0 ||
		strings.Contains(string(terms), "NOT APPROVED FOR PUBLICATION") || releaseSHA(terms) != m.TermsSHA256 {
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
		content: installer, terms: terms,
	}}, nil
}

func isWindowsAMD64Installer(raw []byte) bool {
	if len(raw) < 64 || raw[0] != 'M' || raw[1] != 'Z' {
		return false
	}
	f, err := pe.NewFile(bytes.NewReader(raw))
	if err != nil {
		return false
	}
	defer f.Close()
	h, ok := f.OptionalHeader.(*pe.OptionalHeader64)
	return ok && f.Machine == pe.IMAGE_FILE_MACHINE_AMD64 && f.Characteristics&pe.IMAGE_FILE_EXECUTABLE_IMAGE != 0 &&
		f.Characteristics&pe.IMAGE_FILE_DLL == 0 && h.Subsystem == 2 && h.AddressOfEntryPoint != 0
}
