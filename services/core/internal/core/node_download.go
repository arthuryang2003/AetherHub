package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

const nodeArtifactLimit = 16 * 1024 * 1024

var nodeArtifactNames = map[string]string{"windows": "aether-node-windows-amd64.zip", "linux": "aether-node-linux-amd64.tar.gz"}

type nodeDownloadView struct {
	Platform           string `json:"platform"`
	Arch               string `json:"arch"`
	Version            string `json:"version"`
	URL                string `json:"url"`
	SHA256             string `json:"sha256"`
	Size               int64  `json:"size_bytes"`
	TermsVersion       string `json:"terms_version,omitempty"`
	TermsSHA256        string `json:"terms_sha256,omitempty"`
	ManifestSHA256     string `json:"manifest_sha256,omitempty"`
	Profile            string `json:"profile,omitempty"`
	Unsigned           bool   `json:"unsigned,omitempty"`
	DistributionPolicy string `json:"distribution_policy,omitempty"`
	Channel            string `json:"channel,omitempty"`
}
type nodeArtifact struct {
	View                     nodeDownloadView
	content                  []byte
	terms                    []byte
	embeddedCertificateTable bool
}

func readNodeArtifact(root, name string, max int64) ([]byte, error) {
	p := filepath.Join(root, name)
	info, e := os.Lstat(p)
	if e != nil || !info.Mode().IsRegular() || info.Size() > max {
		return nil, errors.New("node artifact missing, oversize, or not a regular file")
	}
	f, e := os.Open(p)
	if e != nil {
		return nil, errors.New("node artifact is unreadable")
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, max+1))
	if e != nil || int64(len(b)) > max {
		return nil, errors.New("node artifact is unreadable or oversize")
	}
	return b, nil
}
func loadNodeDownloads(path string) (map[string]nodeArtifact, error) {
	if path == "" {
		return nil, nil
	}
	if !filepath.IsAbs(path) {
		return nil, errors.New("node download directory must be absolute")
	}
	data, e := readNodeArtifact(path, "manifest.json", 8192)
	if e != nil {
		return nil, e
	}
	var m struct {
		Version   string `json:"version"`
		Artifacts []struct {
			Platform string `json:"platform"`
			SHA      string `json:"sha256"`
			Size     int64  `json:"size_bytes"`
		} `json:"artifacts"`
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(&m) != nil || !errors.Is(d.Decode(new(any)), io.EOF) || m.Version != "0.2.0" || len(m.Artifacts) < 1 || len(m.Artifacts) > 2 {
		return nil, errors.New("node download manifest is invalid")
	}
	out := map[string]nodeArtifact{}
	for _, entry := range m.Artifacts {
		name, ok := nodeArtifactNames[entry.Platform]
		if !ok || out[entry.Platform].View.Platform != "" || entry.Size < 1 || entry.Size > nodeArtifactLimit || len(entry.SHA) != 64 {
			return nil, errors.New("invalid manifest artifact")
		}
		b, e := readNodeArtifact(path, name, nodeArtifactLimit)
		if e != nil {
			return nil, e
		}
		sum := sha256.Sum256(b)
		if int64(len(b)) != entry.Size || hex.EncodeToString(sum[:]) != entry.SHA {
			return nil, errors.New("node artifact failed exact size/checksum verification")
		}
		magic := []byte{0x1f, 0x8b}
		if entry.Platform == "windows" {
			magic = []byte{'P', 'K', 0x03, 0x04}
		}
		if !bytes.HasPrefix(b, magic) {
			return nil, errors.New("node artifact has invalid archive type")
		}
		out[entry.Platform] = nodeArtifact{View: nodeDownloadView{Platform: entry.Platform, Arch: "amd64", Version: m.Version, URL: "/api/node/downloads/" + entry.Platform, SHA256: entry.SHA, Size: entry.Size}, content: b}
	}
	return out, nil
}
func (v nodeDownloadView) cuda() bool {
	return v.Profile == "cuda" || v.Profile == windowsTestProfile
}

func (a *API) nodeDownloadViews() []nodeDownloadView {
	if a.emailMode() {
		return []nodeDownloadView{}
	}
	return a.nodeDownloadViewsFor(false)
}

func (a *API) nodeDownloadViewsFor(nodeAllowed bool) []nodeDownloadView {
	v := []nodeDownloadView{}
	if x, _, ok := a.activeWindowsDownload(); ok && (nodeAllowed || (!a.emailMode() && x.View.Profile != windowsTestProfile)) {
		v = append(v, x.View)
	}
	return v
}

func (v nodeArtifact) approvedForInternalWindows() bool {
	switch v.View.Profile {
	case "base", "cuda":
		return !v.View.Unsigned && v.embeddedCertificateTable
	case windowsTestProfile:
		return v.View.Unsigned && v.View.DistributionPolicy == windowsTestPolicy
	default:
		return false
	}
}

func (a *API) activeWindowsDownload() (nodeArtifact, *PGStore, bool) {
	v, ok := a.NodeDownloads["windows"]
	pg, durable := a.Engine.Store.(*PGStore)
	if !a.publicAccounts() || !ok || !durable || v.View.TermsVersion == "" || len(v.terms) == 0 ||
		(v.View.cuda() && a.NodeGPUSuspended) {
		return nodeArtifact{}, nil, false
	}
	if a.emailMode() {
		if !v.approvedForInternalWindows() {
			return nodeArtifact{}, nil, false
		}
		v.View.Channel = "internal-test"
	}
	return v, pg, true
}
