// release builds private QA archives only. The maintained CUDA GUI path is
// separate from both CLI QA and the independently gated public base installer.
package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const version = "0.2.0"
const maxArchive = 16 << 20

type file struct {
	name string
	data []byte
	mode int64
}
type metadata struct {
	Platform string `json:"platform"`
	SHA256   string `json:"sha256"`
	Size     int    `json:"size_bytes"`
}

func pack(platform string, files []file) ([]byte, error) {
	var b bytes.Buffer
	if platform == "windows" {
		w := zip.NewWriter(&b)
		for _, f := range files {
			h := &zip.FileHeader{Name: f.name, Method: zip.Deflate}
			h.Modified = time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)
			h.SetMode(os.FileMode(f.mode))
			z, e := w.CreateHeader(h)
			if e != nil {
				return nil, e
			}
			if _, e = z.Write(f.data); e != nil {
				return nil, e
			}
		}
		if e := w.Close(); e != nil {
			return nil, e
		}
	} else {
		z := gzip.NewWriter(&b)
		w := tar.NewWriter(z)
		for _, f := range files {
			h := &tar.Header{Name: f.name, Mode: f.mode, Size: int64(len(f.data)), Typeflag: tar.TypeReg, ModTime: time.Unix(0, 0).UTC(), Format: tar.FormatUSTAR}
			if e := w.WriteHeader(h); e != nil {
				return nil, e
			}
			if _, e := w.Write(f.data); e != nil {
				return nil, e
			}
		}
		if e := w.Close(); e != nil {
			return nil, e
		}
		if e := z.Close(); e != nil {
			return nil, e
		}
	}
	if b.Len() == 0 || b.Len() > maxArchive {
		return nil, fmt.Errorf("archive exceeds release bounds")
	}
	return b.Bytes(), nil
}

func buildEnv(platform string) []string {
	fixed := map[string]string{"GOOS": platform, "GOARCH": "amd64", "GOAMD64": "v1", "CGO_ENABLED": "0", "GOTOOLCHAIN": "local", "GOPROXY": "off", "GOSUMDB": "off", "GOFLAGS": "", "GOENV": "off", "GOWORK": "off", "GOEXPERIMENT": ""}
	e := []string{}
	for _, s := range os.Environ() {
		k, _, _ := strings.Cut(s, "=")
		if _, ok := fixed[strings.ToUpper(k)]; !ok {
			e = append(e, s)
		}
	}
	for k, v := range fixed {
		e = append(e, k+"="+v)
	}
	return e
}

func release(out string) error {
	if !filepath.IsAbs(out) {
		return fmt.Errorf("an existing empty absolute release directory is required")
	}
	fi, e := os.Lstat(out)
	if e != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("unsafe release directory")
	}
	names, e := os.ReadDir(out)
	if e != nil || len(names) != 0 {
		return fmt.Errorf("release directory must be empty")
	}
	readme, e := os.ReadFile("README.md")
	if e != nil {
		return fmt.Errorf("run from apps/node module")
	}
	temp, e := os.MkdirTemp(out, "staging-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(temp)
	goBin := filepath.Join(runtime.GOROOT(), "bin", "go")
	if runtime.GOOS == "windows" {
		goBin += ".exe"
	}
	artifacts := []metadata{}
	sum := strings.Builder{}
	staged := []string{}
	for _, platform := range []string{"windows", "linux"} {
		name := "aetherhub-node"
		archive := "aether-node-" + platform + "-amd64-qa-cli-only.tar.gz"
		if platform == "windows" {
			name += ".exe"
			archive = "aether-node-windows-amd64-qa-cli-only.zip"
		}
		path := filepath.Join(temp, name)
		proc := exec.Command(goBin, "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", path, ".")
		proc.Env = buildEnv(platform)
		proc.Stderr = os.Stderr
		if e = proc.Run(); e != nil {
			return fmt.Errorf("%s portable build failed: %w", platform, e)
		}
		data, e := os.ReadFile(path)
		if e != nil {
			return e
		}
		packed, e := pack(platform, []file{{name, data, 0755}, {"README.md", readme, 0644}})
		if e != nil {
			return e
		}
		sha := fmt.Sprintf("%x", sha256.Sum256(packed))
		artifacts = append(artifacts, metadata{platform, sha, len(packed)})
		fmt.Fprintf(&sum, "%s  %s\n", sha, archive)
		if e = os.WriteFile(filepath.Join(temp, archive), packed, 0644); e != nil {
			return e
		}
		staged = append(staged, archive)
	}
	b, e := json.MarshalIndent(struct {
		Version   string     `json:"version"`
		Purpose   string     `json:"purpose"`
		Artifacts []metadata `json:"qa_artifacts"`
	}{version, "private CLI QA only; no media dependencies; not for public download", artifacts}, "", "  ")
	if e != nil {
		return e
	}
	for name, data := range map[string][]byte{"qa-manifest.json": append(b, '\n'), "QA-SHA256SUMS": []byte(sum.String())} {
		if e = os.WriteFile(filepath.Join(temp, name), data, 0644); e != nil {
			return e
		}
		staged = append(staged, name)
	}
	for _, f := range staged {
		dst := filepath.Join(out, f)
		// Exclusively materialize release files instead of replacing reviewed bytes.
		data, e := os.ReadFile(filepath.Join(temp, f))
		if e != nil {
			return e
		}
		fp, e := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if e != nil {
			return e
		}
		_, writeErr := fp.Write(data)
		closeErr := fp.Close()
		if writeErr != nil {
			return writeErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	fmt.Print(sum.String())
	return nil
}

func main() {
	out := flag.String("out", "", "absolute empty private QA output directory")
	seed := flag.String("windows-seed", "", "absolute reviewed Windows native seed root; builds private installer candidate instead of QA CLI archives")
	linuxSeed := flag.String("linux-seed", "", "read-only Linux seed check; packaging disabled pending offline runtime review")
	maintainedSeed := flag.String("windows-maintained-seed", "", "exact reviewed Windows System.Speech seed; internal QA only")
	cudaGUISeed := flag.String("windows-internal-cuda-gui-seed", "", "exact reviewed Windows seed for the separate CUDA GUI; internal QA only")
	flag.Parse()
	profiles := 0
	for _, p := range []string{*seed, *linuxSeed, *maintainedSeed, *cudaGUISeed} {
		if p != "" {
			profiles++
		}
	}
	if flag.NArg() != 0 || profiles > 1 || (*linuxSeed != "" && *out != "") {
		os.Exit(2)
	}
	var err error
	if *linuxSeed != "" {
		var sources string
		sources, err = filepath.Abs("../../services/worker/gpu/livetalking")
		if err == nil {
			err = checkLinuxSeed(*linuxSeed, sources, os.Stdout)
		}
	} else if *cudaGUISeed != "" {
		err = windowsMaintainedGUI(*out, *cudaGUISeed)
	} else if *maintainedSeed != "" {
		err = windowsMaintained(*out, *maintainedSeed)
	} else if *seed == "" {
		err = release(*out)
	} else {
		err = windowsCandidate(*out, *seed)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
}
