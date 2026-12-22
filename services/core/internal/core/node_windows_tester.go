package core

import (
	"bytes"
	"debug/pe"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const windowsTestProfile = "cuda-unsigned-test"
const windowsTestDownloadFilename = "aether-node-windows-amd64-cuda-unsigned-test.exe"
const windowsTestTermsHeader = "AETHERHUB CUDA UNSIGNED OPT-IN TEST\nTerms provenance: TEST FINAL\n"

type windowsTestManifest struct {
	windowsReleaseManifest
	Unsigned       bool   `json:"unsigned"`
	TermsSize      int64  `json:"terms_size_bytes"`
	AudienceSHA256 string `json:"audience_sha256"`
}

func windowsUnsignedPE(raw []byte) bool {
	if !isWindowsAMD64Installer(raw) {
		return false
	}
	f, err := pe.NewFile(bytes.NewReader(raw))
	if err != nil {
		return false
	}
	defer f.Close()
	h, ok := f.OptionalHeader.(*pe.OptionalHeader64)
	return ok && h.DataDirectory[4] == (pe.DataDirectory{})
}

func loadApprovedWindowsTester(root, approval, account string) (map[string]nodeArtifact, error) {
	if !filepath.IsAbs(root) || !windowsReleaseDigest.MatchString(approval) ||
		account == "" || strings.TrimSpace(account) != account || !utf8.ValidString(account) {
		return nil, errors.New("Windows tester download requires an absolute path, audience and exact independent manifest pin")
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 3 || entries[0].Name() != windowsTestDownloadFilename ||
		entries[1].Name() != "manifest.json" || entries[2].Name() != "windows-terms.txt" {
		return nil, errors.New("unexpected Windows tester release inventory")
	}
	raw, err := readNodeArtifact(root, "manifest.json", 8192)
	if err != nil || releaseSHA(raw) != approval {
		return nil, errors.New("Windows test manifest not approved")
	}
	var m windowsTestManifest
	if !decodeWindowsReleaseFields(raw, &m.windowsReleaseManifest, map[string]any{
		"unsigned": &m.Unsigned, "terms_size_bytes": &m.TermsSize, "audience_sha256": &m.AudienceSHA256,
	}) || m.Schema != 3 || m.Profile != windowsTestProfile || !m.Unsigned ||
		!windowsReleaseVersion.MatchString(m.Version) || !windowsTermsVersion.MatchString(m.TermsVersion) ||
		!strings.HasPrefix(m.TermsVersion, "cuda-unsigned-test-") || m.TermsVersion == "cuda-unsigned-test-" ||
		!windowsReleaseDigest.MatchString(m.SHA256) || !windowsReleaseDigest.MatchString(m.TermsSHA256) ||
		m.AudienceSHA256 != releaseSHA([]byte(account)) || m.Size < 1 || m.Size > nodeArtifactLimit ||
		m.TermsSize < 1 || m.TermsSize > 32768 {
		return nil, errors.New("invalid or unauthorized Windows test manifest")
	}
	terms, err := readNodeArtifact(root, "windows-terms.txt", 32768)
	lower := strings.ToLower(string(terms))
	if err != nil || int64(len(terms)) != m.TermsSize || releaseSHA(terms) != m.TermsSHA256 ||
		!finalWindowsReleaseTerms(terms) || !strings.HasPrefix(strings.ReplaceAll(string(terms), "\r\n", "\n"), windowsTestTermsHeader) ||
		!strings.Contains(lower, "unsigned test") ||
		!strings.Contains(lower, "未签名测试") || !strings.Contains(lower, "smartscreen") {
		return nil, errors.New("Windows tester terms are invalid or changed")
	}
	installer, err := readNodeArtifact(root, windowsTestDownloadFilename, nodeArtifactLimit)
	if err != nil || int64(len(installer)) != m.Size || releaseSHA(installer) != m.SHA256 || !windowsUnsignedPE(installer) {
		return nil, errors.New("unapproved Windows tester installer bytes")
	}
	return map[string]nodeArtifact{"windows": {
		View: nodeDownloadView{Platform: "windows", Arch: "amd64", Version: m.Version,
			URL: "/api/node/downloads/windows", SHA256: m.SHA256, Size: m.Size,
			TermsVersion: m.TermsVersion, TermsSHA256: m.TermsSHA256, ManifestSHA256: approval,
			Profile: windowsTestProfile, Unsigned: true},
		content: installer, terms: terms, testAccount: account,
	}}, nil
}

func (v nodeArtifact) availableTo(user string, nodeAllowed bool) bool {
	return v.View.Profile != windowsTestProfile || (nodeAllowed && v.testAccount != "" && v.testAccount == user)
}
