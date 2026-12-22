package main

import (
	"crypto/sha256"
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"time"
)

type asset struct {
	name, origin, url, sha string
	size                   int64
}

var voiceMSI = asset{"espeak-ng.msi", "github.com", "https://github.com/espeak-ng/espeak-ng/releases/download/1.52.0/espeak-ng.msi", "7f673c709ea5dd579d3b5ebb98688cc575328a6ab7438d2bc405b88cedaeafb9", 12765862}

// CPython 3.12.10 official x64 embeddable package; PyPI release JSON for
// the four exact wheel builds. No discovery, package manager, or redirects.
var pythonAssets = []asset{
	{"python-3.12.10-embed-amd64.zip", "www.python.org", "https://www.python.org/ftp/python/3.12.10/python-3.12.10-embed-amd64.zip", "4acbed6dd1c744b0376e3b1cf57ce906f9dc9e95e68824584c8099a63025a3c3", 11133606},
	{"numpy-1.26.4-cp312-cp312-win_amd64.whl", "files.pythonhosted.org", "https://files.pythonhosted.org/packages/16/2e/86f24451c2d530c88daf997cb8d6ac622c1d40d19f5a031ed68a4b73a374/numpy-1.26.4-cp312-cp312-win_amd64.whl", "08beddf13648eb95f8d867350f6a018a4be2e5ad54c8d8caed89ebca558b2818", 15517754},
	{"opencv_python_headless-4.10.0.84-cp37-abi3-win_amd64.whl", "files.pythonhosted.org", "https://files.pythonhosted.org/packages/26/d0/22f68eb23eea053a31655960f133c0be9726c6a881547e6e9e7e2a946c4f/opencv_python_headless-4.10.0.84-cp37-abi3-win_amd64.whl", "afcf28bd1209dd58810d33defb622b325d3cbe49dcd7a43a902982c33e5fad05", 38754031},
	{"pillow-11.3.0-cp312-cp312-win_amd64.whl", "files.pythonhosted.org", "https://files.pythonhosted.org/packages/8c/ce/e7dfc873bdd9828f3b6e5c2bbb74e47a98ec23cc5c74fc4e54462f0d9204/pillow-11.3.0-cp312-cp312-win_amd64.whl", "a6444696fce635783440b7f7a9fc24b3ad10a9ea3f0ab66c5905be1c19ccf17d", 6986324},
	{"tqdm-4.67.1-py3-none-any.whl", "files.pythonhosted.org", "https://files.pythonhosted.org/packages/d0/30/dc54f88dd4a2b5dc8a0279bdd7270e735851848b762aeb1c1184ed1f6b14/tqdm-4.67.1-py3-none-any.whl", "26445eca388f82e72884e0d580d5464cd801a3ea01e63e5601bdff9ba6a48de2", 78540},
}

func downloadBytes() (total int64) {
	for _, a := range pythonAssets {
		total += a.size
	}
	return total
}

func assetDigest(dst string, r io.Reader, a asset) error {
	h := sha256.New()
	if err := writeExact(dst, io.TeeReader(r, h), a.size); err != nil {
		return err
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != a.sha {
		return fmt.Errorf("SHA-256 mismatch for %s", a.name)
	}
	return nil
}

func pinnedHTTPS(a asset) (*url.URL, error) {
	u, err := url.Parse(a.url)
	if err != nil || u.Scheme != "https" || u.Host != a.origin || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.ForceQuery || u.RawPath != "" || path.Base(u.Path) != a.name || (u.Host != "www.python.org" && u.Host != "files.pythonhosted.org") {
		return nil, fmt.Errorf("invalid or unauthorized download origin for %s", a.name)
	}
	return u, nil
}

func downloadAsset(a asset, dst string) error {
	u, err := pinnedHTTPS(a)
	if err != nil {
		return err
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DisableCompression = true
	transport.MaxResponseHeaderBytes = 64 << 10
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 4 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Get(u.String())
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.TLS == nil || len(resp.TLS.VerifiedChains) == 0 || resp.Header.Get("Content-Encoding") != "" || (resp.ContentLength != -1 && resp.ContentLength != a.size) {
		return fmt.Errorf("unexpected HTTPS response (status %d, length %d)", resp.StatusCode, resp.ContentLength)
	}
	return assetDigest(dst, resp.Body, a)
}
