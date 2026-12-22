package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

const windowsCandidateName = "aether-node-windows-amd64-private-installer-candidate.zip"

// Only those two reviewed Windows native outputs may enter this candidate; the
// input stage may also contain confidential/host-local material we never walk.
var seedNative = []struct{ rel, sha string }{
	{"aetherhub-media.exe", "c4bb0b32ec3b6b58d67bc41a95ddccc1fd98352a81f285a56a6e8cb211458e43"},
	{"renderer/avatar.exe", "ea964c43be19705abd66c54b7a44326034d58ac6ed44fe6080afc6d566f61125"},
}

var seedSource = []struct{ rel, from, sha string }{
	{"engine/sidecar.py", "sidecar.py", "ea263c95c3f4e0fa4522332a5b384a20a2fef02a5e828ab4e2c607583ccaf6c1"},
	{"engine/engine.py", "engine.py", "e9085871d39459cd546c8e637de20137f5594d472819f940322df1302a7a396d"},
	{"engine/assets/avatar.json", "assets/avatar.json", "dbf50059d3d53c91b5b299579fb97d68a9cbf2e1c4267cfa4dc59e34652a0843"},
	{"engine/upstream/LICENSE", "upstream/LICENSE", "6b934ce628eac39c44f6401b52efc0884db51c937777f1122f0b56648813f0b6"},
	{"engine/upstream/registry.py", "upstream/registry.py", "2f5450833e245b9a90478a2aea2a51af7301210bfaeacc74f41a41af061517c2"},
	{"engine/upstream/avatars/base_avatar.py", "upstream/avatars/base_avatar.py", "edd5b5a94aabd8115a68c0d55b92f4c5a28e6294bae40ddc308d98c8eb57ee90"},
	{"engine/upstream/tts/base_tts.py", "upstream/tts/base_tts.py", "ceedfed5f503fff315a38fa27222a6cf7c5e3368f25788975bb3efa7da001b11"},
	{"engine/upstream/utils/image.py", "upstream/utils/image.py", "c4c6a21154cce743728e5af116f2c30b35107bc430731a62fc5dec163b83d239"},
	{"engine/upstream/utils/logger.py", "upstream/utils/logger.py", "099134d7f467e5af299365a782d9616f770fd1e5274c4b9bfa91a6a88e2402c9"},
	{"extract_espeak_windows.py", "assets/extract_espeak_windows.py", "c626822d3cbdf6d85c76a5f1704541987a351069559173f1daf4135ed6d382b3"},
	{"NOTICE.md", "assets/NOTICE.md", "4d7dae87a4404f5444f503a959e3f65f145373550514ef32d43c45537a20eee5"},
	{"notes/NODE_SIDECAR.md", "NODE_SIDECAR.md", "69314a58aa656d9a4643e1c1d275ddf9a17ac7a0e3abea84e6a61e8743b5bdeb"},
	{"notes/UPSTREAM.md", "README.md", "c0d9a94856dec7442eca43323626553374cd1647f918135f66a3deeca5ad7829"},
}

func checkedSeedFile(root, rel string, maximum int64) ([]byte, error) {
	p := filepath.Join(root, filepath.FromSlash(rel))
	st, e := os.Lstat(p)
	if e != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > maximum {
		return nil, fmt.Errorf("seed file missing/invalid: %s", rel)
	}
	resolved, e := filepath.EvalSymlinks(p)
	if e != nil || resolved != p {
		return nil, fmt.Errorf("seed file not at its canonical path: %s", rel)
	}
	f, e := os.Open(p)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	actual, e := f.Stat()
	if e != nil || !os.SameFile(st, actual) {
		return nil, fmt.Errorf("seed file changed: %s", rel)
	}
	data, e := io.ReadAll(io.LimitReader(f, maximum+1))
	if e != nil || int64(len(data)) != st.Size() {
		return nil, fmt.Errorf("seed file changed while reading: %s", rel)
	}
	return data, nil
}

func windowsSeed(native, sources string) ([]file, string, error) {
	var files []file
	for _, v := range seedNative {
		b, e := checkedSeedFile(native, v.rel, 6<<20)
		if e != nil {
			return nil, "", e
		}
		if fmt.Sprintf("%x", sha256.Sum256(b)) != v.sha {
			return nil, "", fmt.Errorf("unreviewed native seed: %s", v.rel)
		}
		files = append(files, file{v.rel, b, 0755})
	}
	for _, v := range seedSource {
		b, e := checkedSeedFile(sources, v.from, 160<<10)
		if e != nil {
			return nil, "", e
		}
		if fmt.Sprintf("%x", sha256.Sum256(b)) != v.sha {
			return nil, "", fmt.Errorf("unreviewed seed source/notice: %s", v.rel)
		}
		files = append(files, file{v.rel, b, 0644})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].name < files[j].name })
	var sum strings.Builder
	for i, f := range files {
		fmt.Fprintf(&sum, "%x  %s\n", sha256.Sum256(f.data), f.name)
		files[i].name = "media-kit/" + f.name
	}
	manifest := []byte(sum.String())
	files = append(files, file{"media-kit/seed.sha256", manifest, 0644})
	return files, fmt.Sprintf("%x", sha256.Sum256(manifest)), nil
}

func windowsCandidate(out, seed string) error {
	if !filepath.IsAbs(out) || !filepath.IsAbs(seed) {
		return fmt.Errorf("absolute empty QA output directory and exact reviewed Windows native seed root required")
	}
	out, seed = filepath.Clean(out), filepath.Clean(seed)
	for _, dir := range []string{out, seed} {
		actual, e := filepath.EvalSymlinks(dir)
		if e != nil || actual != dir {
			return fmt.Errorf("canonical directory required")
		}
	}
	entries, e := os.ReadDir(out)
	if e != nil || len(entries) != 0 {
		return fmt.Errorf("output directory must be empty")
	}
	sources, e := filepath.Abs("../../services/worker/gpu/livetalking")
	if e != nil {
		return e
	}
	readme, e := filepath.Abs("README.md")
	if e != nil {
		return e
	}
	body, e := checkedSeedFile(filepath.Dir(readme), "README.md", 160<<10)
	if e != nil {
		return e
	}
	files, sum, e := windowsSeed(seed, sources)
	if e != nil {
		return e
	}
	files = append(files, file{"README.md", body, 0644})
	temp, e := os.MkdirTemp(out, "staging-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(temp)
	goBin := filepath.Join(runtime.GOROOT(), "bin", "go")
	if runtime.GOOS == "windows" {
		goBin += ".exe"
	}
	for _, b := range []struct{ name, target, flags string }{
		{"aetherhub-node.exe", ".", "-s -w"},
		{"aetherhub-setup.exe", "./cmd/setup", "-s -w -X main.seedManifestSHA=" + sum},
	} {
		proc := exec.Command(goBin, "build", "-trimpath", "-buildvcs=false", "-ldflags="+b.flags, "-o", filepath.Join(temp, b.name), b.target)
		proc.Env = buildEnv("windows")
		proc.Stderr = os.Stderr
		if e = proc.Run(); e != nil {
			return fmt.Errorf("build %s failed: %w", b.name, e)
		}
		binary, e := checkedSeedFile(temp, b.name, 20<<20)
		if e != nil {
			return e
		}
		files = append(files, file{b.name, binary, 0755})
	}
	zip, e := pack("windows", files)
	if e != nil {
		return e
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(zip))
	m := struct {
		Version, Purpose, Filename, SHA256, SeedSHA256 string
		SizeBytes                                      int
	}{version, "private Windows installer QA only; not a publication manifest", windowsCandidateName, digest, sum, len(zip)}
	meta, e := json.MarshalIndent(m, "", "  ")
	if e != nil {
		return e
	}
	archive := filepath.Join(out, windowsCandidateName)
	if e = exclusiveWrite(archive, zip); e != nil {
		return e
	}
	if e = exclusiveWrite(filepath.Join(out, "private-candidate.json"), append(meta, '\n')); e != nil {
		_ = os.Remove(archive)
		return e
	}
	fmt.Printf("%s  %s (%d bytes)\n", digest, windowsCandidateName, len(zip))
	return nil
}

func exclusiveWrite(dst string, data []byte) error {
	fp, e := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if e != nil {
		return e
	}
	_, we := fp.Write(data)
	ce := fp.Close()
	if we != nil || ce != nil {
		_ = os.Remove(dst)
		if we != nil {
			return we
		}
		return ce
	}
	return nil
}
