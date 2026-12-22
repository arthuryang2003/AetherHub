//go:build aetherhub_maintained_windows && aetherhub_gpu_setup_gui && aetherhub_cuda_single_setup

package main

import (
	"bytes"
	"crypto/sha256"
	"debug/pe"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	cudaOuterProfile      = "internal-cuda-single"
	cudaOuterApp          = "AetherHubNode-InternalCUDA.exe"
	cudaTermsFile         = "windows-terms.txt"
	cudaApprovedNode      = "1d562d67b8d18b94e9ca670296dbdfbd39ca1161b5c9a9c0e0efa60079a36273"
	cudaApprovedNodeBytes = 7841792
	cudaApprovedSeed      = "76001cb6879b58af876f7b227a3cf9d868ffa90940f11b065c50e023cf81742f"
	cudaApprovedMedia     = "04af77c43fddffafedeba0fa40cd275430b7ad8fc93fbe7695afe74b83879fbf"
	cudaApprovedFileCount = 1098
)

var (
	cudaSingleEmbedded  fs.FS // set only by the independently staged bundle build
	errCUDASingleBundle = errors.New("未能验证 CUDA 内部安装内容；未执行安装。")
	cudaVersion         = regexp.MustCompile(`^[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}$`)
	cudaTermsVersion    = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,63}$`)
	cudaNotices         = map[string]string{
		"WINDOWS-THIRD-PARTY.md": "9d292628e6ceddffd801d43dbbbb7aa9588d567c184f9be66cca6e3c132f9695",
		"GO-LICENSE.txt":         "911f8f5782931320f5b8d1160a76365b83aea6447ee6c04fa6d5591467db9dad",
		"GO-PATENTS.txt":         "96f408bfae65bf137fc2525d3ecb030271c50c1e90799f87abf8846d8dd505cc",
	}
)

type cudaBundleManifest struct {
	Profile      string `json:"profile"`
	Version      string `json:"version"`
	TermsVersion string `json:"terms_version"`
	TermsSHA     string `json:"terms_sha256"`
	NodeSHA      string `json:"node_sha256"`
	NodeBytes    int    `json:"node_bytes"`
	SeedSHA      string `json:"seed_sha256"`
	ActiveSHA    string `json:"active_sha256"`
}

type cudaSingleBundle struct {
	release, version, termsVersion string
	terms                          []byte
	files                          map[string][]byte // only approved Node, terms, notices and setup seed
	active                         map[string]string // exact installed relative paths and raw SHA256
}

func cudaSum(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func cudaTermsOK(body []byte) bool {
	if len(body) == 0 || len(body) > 32<<10 || !utf8.Valid(body) || bytes.HasPrefix(body, []byte{0xef, 0xbb, 0xbf}) ||
		!bytes.Contains(body, []byte("NOT APPROVED FOR PUBLICATION")) || !bytes.Contains(body, []byte("deepaifund@gmail.com")) {
		return false
	}
	for _, r := range string(body) {
		if (unicode.IsControl(r) && r != '\r' && r != '\n' && r != '\t') || unicode.Is(unicode.Cf, r) {
			return false
		}
	}
	return true
}

func cudaReadEmbedded(src fs.FS, name string, limit int64) ([]byte, error) {
	f, err := src.Open(name)
	if err != nil {
		return nil, errCUDASingleBundle
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(b) == 0 || int64(len(b)) > limit {
		return nil, errCUDASingleBundle
	}
	return b, nil
}

func cudaInventory(raw []byte, count int) (map[string]string, error) {
	lines := strings.Split(string(raw), "\n")
	if len(lines) != count+1 || lines[len(lines)-1] != "" {
		return nil, errCUDASingleBundle
	}
	out := make(map[string]string, count)
	last := ""
	caseNames := map[string]bool{}
	for _, line := range lines[:count] {
		digest, name, ok := strings.Cut(line, "  ")
		if !ok || !validDigest(digest) || !safeRelative(name) || name <= last || caseNames[strings.ToLower(name)] {
			return nil, errCUDASingleBundle
		}
		last = name
		caseNames[strings.ToLower(name)] = true
		out[name] = digest
	}
	return out, nil
}

func cudaNodePE(data []byte) bool {
	f, err := pe.NewFile(bytes.NewReader(data))
	if err != nil {
		return false
	}
	defer f.Close()
	h, ok := f.OptionalHeader.(*pe.OptionalHeader64)
	return ok && f.Machine == pe.IMAGE_FILE_MACHINE_AMD64 && f.Characteristics&0x2002 == 2 && h.AddressOfEntryPoint != 0 && h.Subsystem == 2
}

func loadCUDASingleBundle(src fs.FS) (*cudaSingleBundle, error) {
	if src == nil || !windowsSystemSpeech || seedManifestSHA != cudaApprovedSeed {
		return nil, errCUDASingleBundle
	}
	manifest, err := cudaReadEmbedded(src, "manifest.json", 2048)
	if err != nil {
		return nil, err
	}
	var m cudaBundleManifest
	d := json.NewDecoder(bytes.NewReader(manifest))
	d.DisallowUnknownFields()
	if err := d.Decode(&m); err != nil || d.Decode(new(any)) != io.EOF || m.Profile != cudaOuterProfile || !cudaVersion.MatchString(m.Version) ||
		!cudaTermsVersion.MatchString(m.TermsVersion) || !validDigest(m.TermsSHA) || m.NodeSHA != cudaApprovedNode || m.NodeBytes != cudaApprovedNodeBytes ||
		m.SeedSHA != cudaApprovedSeed || m.ActiveSHA != cudaApprovedMedia {
		return nil, errCUDASingleBundle
	}
	// Only the byte-for-byte canonical manifest is accepted, with no duplicate
	// keys, ambiguous approval identity, or values supplied by installed data.
	canonical, err := json.Marshal(m)
	if err != nil || !bytes.Equal(append(canonical, '\n'), manifest) {
		return nil, errCUDASingleBundle
	}
	terms, err := cudaReadEmbedded(src, cudaTermsFile, 32<<10)
	if err != nil || !cudaTermsOK(terms) || cudaSum(terms) != m.TermsSHA {
		return nil, errCUDASingleBundle
	}
	node, err := cudaReadEmbedded(src, cudaOuterApp, 16<<20)
	if err != nil || len(node) != m.NodeBytes || cudaSum(node) != m.NodeSHA || !cudaNodePE(node) {
		return nil, errCUDASingleBundle
	}
	rawActive, err := cudaReadEmbedded(src, "active.sha256", 256<<10)
	if err != nil || cudaSum(rawActive) != m.ActiveSHA {
		return nil, errCUDASingleBundle
	}
	active, err := cudaInventory(rawActive, cudaApprovedFileCount)
	if err != nil {
		return nil, err
	}
	b := &cudaSingleBundle{release: cudaSum(manifest), version: m.Version, termsVersion: m.TermsVersion, terms: terms,
		files: map[string][]byte{cudaOuterApp: node, cudaTermsFile: terms}, active: map[string]string{cudaOuterApp: m.NodeSHA, cudaTermsFile: m.TermsSHA}}
	files := []string{"manifest.json", "active.sha256", cudaOuterApp, cudaTermsFile, "media-kit/seed.sha256"}
	for name, digest := range active {
		b.active["local-media/"+name] = digest
	}
	rawSeed, err := cudaReadEmbedded(src, "media-kit/seed.sha256", 8192)
	if err != nil {
		return nil, err
	}
	seed, err := parseSeedManifest(rawSeed, m.SeedSHA)
	if err != nil {
		return nil, errCUDASingleBundle
	}
	b.files["media-kit/seed.sha256"] = rawSeed
	for _, item := range seed {
		name := "media-kit/" + item.name
		body, err := cudaReadEmbedded(src, name, 8<<20)
		if err != nil || cudaSum(body) != item.digest || active[item.name] != item.digest {
			return nil, errCUDASingleBundle
		}
		b.files[name] = body
		files = append(files, name)
	}
	for file, digest := range cudaNotices {
		name := "notices/" + file
		body, err := cudaReadEmbedded(src, name, 128<<10)
		if err != nil || cudaSum(body) != digest {
			return nil, errCUDASingleBundle
		}
		b.files[name], b.active[name] = body, digest
		files = append(files, name)
	}
	var actual []string
	if err := fs.WalkDir(src, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || len(actual) > len(files) {
			return errCUDASingleBundle
		}
		if !d.IsDir() {
			actual = append(actual, name)
		}
		return nil
	}); err != nil {
		return nil, errCUDASingleBundle
	}
	sort.Strings(files)
	sort.Strings(actual)
	if strings.Join(actual, "\n") != strings.Join(files, "\n") {
		return nil, errCUDASingleBundle
	}
	return b, nil
}

func (b *cudaSingleBundle) reviewText() string {
	raw := strings.ReplaceAll(string(b.terms), "\r\n", "\n")
	terms := strings.ReplaceAll(strings.ReplaceAll(raw, "\r", "\n"), "\n", "\r\n")
	return "仅供内部测试 · NOT APPROVED FOR PUBLICATION\r\n发行版：" + b.version + "；本机条款：" + b.termsVersion + "\r\n\r\n" + terms + "\r\n\r\n" + gpuSetupNotice()
}
