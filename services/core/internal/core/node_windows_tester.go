package core

import (
	"bytes"
	"debug/pe"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const windowsTestProfile = "cuda-unsigned-test"
const windowsTestDownloadFilename = "aether-node-windows-amd64-cuda-unsigned-test.exe"
const windowsTestPolicy = "active-registered-opt-in-v1"
const windowsTestTermsHeader = "AETHERHUB CUDA UNSIGNED OPT-IN TEST\nTerms provenance: TEST FINAL\nDistribution policy: " + windowsTestPolicy + "\n"

type windowsTestManifest struct {
	windowsReleaseManifest
	Unsigned           bool   `json:"unsigned"`
	TermsSize          int64  `json:"terms_size_bytes"`
	DistributionPolicy string `json:"distribution_policy"`
}

func finalWindowsTestTerms(raw []byte) bool {
	if !finalWindowsReleaseTerms(raw) {
		return false
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	body, ok := strings.CutPrefix(text, windowsTestTermsHeader)
	lower := strings.ToLower(text)
	if !ok || strings.TrimSpace(body) == "" || !strings.Contains(lower, "unsigned test") ||
		!strings.Contains(text, "未签名测试") || !strings.Contains(text, "SmartScreen") {
		return false
	}
	// Mirror the independent unsigned tester assembly check, not the signed v2 policy.
	for _, phrase := range []string{"not approved for publication", "not for distribution", "do not distribute",
		"internal-only", "仅供内部", "未批准发布", "禁止分发", "不得发布"} {
		if strings.Contains(lower, phrase) {
			return false
		}
	}
	return true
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

func loadApprovedWindowsTester(root, approval, policy string) (map[string]nodeArtifact, error) {
	if !filepath.IsAbs(root) || !windowsReleaseDigest.MatchString(approval) || policy != windowsTestPolicy {
		return nil, errors.New("Windows tester download requires an absolute path, approved opt-in policy and exact independent manifest pin")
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
		"unsigned": &m.Unsigned, "terms_size_bytes": &m.TermsSize, "distribution_policy": &m.DistributionPolicy,
	}) || m.Schema != 4 || m.Profile != windowsTestProfile || !m.Unsigned ||
		!windowsReleaseVersion.MatchString(m.Version) || !windowsTermsVersion.MatchString(m.TermsVersion) ||
		!strings.HasPrefix(m.TermsVersion, "cuda-unsigned-test-") || m.TermsVersion == "cuda-unsigned-test-" ||
		!windowsReleaseDigest.MatchString(m.SHA256) || !windowsReleaseDigest.MatchString(m.TermsSHA256) ||
		m.DistributionPolicy != policy || m.Size < 1 || m.Size > nodeArtifactLimit ||
		m.TermsSize < 1 || m.TermsSize > 32768 {
		return nil, errors.New("invalid or unauthorized Windows test manifest")
	}
	terms, err := readNodeArtifact(root, "windows-terms.txt", 32768)
	if err != nil || int64(len(terms)) != m.TermsSize || releaseSHA(terms) != m.TermsSHA256 || !finalWindowsTestTerms(terms) {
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
			Profile: windowsTestProfile, Unsigned: true, DistributionPolicy: policy},
		content: installer, terms: terms,
	}}, nil
}
