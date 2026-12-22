package main

import (
	"bytes"
	"crypto/sha256"
	"debug/pe"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const maintainedName = "aether-node-windows-amd64-maintained-internal-qa.zip"
const maintainedGUIName = "aether-node-windows-amd64-cuda-gui-internal-qa.zip"

// Approval here is for exact internal test inputs only. It conveys no right
// to publish the package, which has no Core manifest or public archive name.
const maintainedReviewedSeedSHA = "76001cb6879b58af876f7b227a3cf9d868ffa90940f11b065c50e023cf81742f"

var maintainedSeedInventory = []string{
	"NOTICE.md", "aetherhub-media.exe", "engine/assets/avatar.json", "engine/engine.py", "engine/sidecar.py",
	"engine/upstream/LICENSE", "engine/upstream/avatars/base_avatar.py", "engine/upstream/registry.py",
	"engine/upstream/tts/base_tts.py", "engine/upstream/utils/image.py", "engine/upstream/utils/logger.py",
	"notes/NODE_SIDECAR.md", "notes/UPSTREAM.md", "renderer/avatar.exe", "voice/aetherhub-system-voice.exe",
}

func reviewedMaintainedFiles(seed, wanted string) ([]file, string, error) {
	if len(wanted) != 64 || strings.ToLower(wanted) != wanted {
		return nil, "", fmt.Errorf("no reviewed maintained Windows media seed; no archive generated")
	}
	raw, e := checkedSeedFile(seed, "seed.sha256", 16<<10)
	if e != nil {
		return nil, "", e
	}
	if fmt.Sprintf("%x", sha256.Sum256(raw)) != wanted {
		return nil, "", fmt.Errorf("maintained seed manifest differs from exact reviewed bytes")
	}
	lines := strings.Split(string(raw), "\n")
	if len(lines) != len(maintainedSeedInventory)+1 || lines[len(lines)-1] != "" {
		return nil, "", fmt.Errorf("invalid maintained manifest inventory")
	}
	files := []file{}
	for i, want := range maintainedSeedInventory {
		digest, name, ok := strings.Cut(lines[i], "  ")
		if !ok || name != want {
			return nil, "", fmt.Errorf("maintained seed is not canonical: %s", want)
		}
		data, e := checkedSeedFile(seed, name, 8<<20)
		if e != nil {
			return nil, "", e
		}
		if fmt.Sprintf("%x", sha256.Sum256(data)) != digest {
			return nil, "", fmt.Errorf("maintained seed digest mismatch: %s", name)
		}
		mode := int64(0644)
		if strings.HasSuffix(name, ".exe") {
			if len(data) < 64 || string(data[:2]) != "MZ" {
				return nil, "", fmt.Errorf("invalid executable seed: %s", name)
			}
			mode = 0755
		}
		files = append(files, file{"media-kit/" + name, data, mode})
	}
	return append(files, file{"media-kit/seed.sha256", raw, 0644}), wanted, nil
}

func windowsMaintained(out, seed string) error    { return packageWindowsMaintained(out, seed, false) }
func windowsMaintainedGUI(out, seed string) error { return packageWindowsMaintained(out, seed, true) }

func requireWindowsGUI(data []byte) error {
	f, err := pe.NewFile(bytes.NewReader(data))
	if err != nil {
		return err
	}
	defer f.Close()
	h, ok := f.OptionalHeader.(*pe.OptionalHeader64)
	if !ok || f.Machine != pe.IMAGE_FILE_MACHINE_AMD64 || f.Characteristics&0x2000 != 0 || h.AddressOfEntryPoint == 0 || h.Subsystem != 2 {
		return fmt.Errorf("not an AMD64 Windows GUI PE executable")
	}
	return nil
}

func packageWindowsMaintained(out, seed string, gui bool) error {
	if !filepath.IsAbs(out) || !filepath.IsAbs(seed) {
		return fmt.Errorf("absolute empty private output directory and reviewed Windows seed required")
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
		return fmt.Errorf("private output directory must be empty")
	}
	files, sum, e := reviewedMaintainedFiles(seed, maintainedReviewedSeedSHA)
	if e != nil {
		return e
	}
	here, e := filepath.Abs(".")
	if e != nil {
		return e
	}
	readme := "README.windows-maintained.md"
	if gui {
		readme = "README.windows-internal-cuda-gui.md"
	}
	data, e := checkedSeedFile(here, readme, 128<<10)
	if e != nil {
		return e
	}
	files = append(files, file{"README.md", data, 0644})
	legal, e := filepath.Abs("../../services/worker/gpu/livetalking/release-notices")
	if e != nil {
		return e
	}
	for _, n := range []struct{ name, sha string }{
		{"WINDOWS-THIRD-PARTY.md", "9d292628e6ceddffd801d43dbbbb7aa9588d567c184f9be66cca6e3c132f9695"},
		{"GO-LICENSE.txt", "911f8f5782931320f5b8d1160a76365b83aea6447ee6c04fa6d5591467db9dad"},
		{"GO-PATENTS.txt", "96f408bfae65bf137fc2525d3ecb030271c50c1e90799f87abf8846d8dd505cc"},
	} {
		b, e := checkedSeedFile(legal, n.name, 128<<10)
		if e != nil {
			return e
		}
		if fmt.Sprintf("%x", sha256.Sum256(b)) != n.sha {
			return fmt.Errorf("unreviewed maintained notice: %s", n.name)
		}
		files = append(files, file{"notices/" + n.name, b, 0644})
	}
	temp, e := os.MkdirTemp(out, "internal-staging-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(temp)
	goBin := filepath.Join(runtime.GOROOT(), "bin", "go")
	if runtime.GOOS == "windows" {
		goBin += ".exe"
	}
	type build struct{ name, target, flags, tags string }
	builds := []build{
		{"aetherhub-node.exe", ".", "-s -w", ""},
		{"aetherhub-setup.exe", "./cmd/setup", "-s -w -X main.seedManifestSHA=" + sum, "aetherhub_maintained_windows"},
	}
	name, metadataName := maintainedName, "internal-candidate.json"
	if gui {
		name, metadataName = maintainedGUIName, "internal-cuda-gui-candidate.json"
		builds = []build{
			{"AetherHubNode-InternalCUDA.exe", ".", "-s -w -H windowsgui", "aetherhub_node_gui,aetherhub_node_internal_cuda"},
			{"AetherHubSetup-InternalCUDA.exe", "./cmd/setup", "-s -w -H windowsgui -X main.seedManifestSHA=" + sum, "aetherhub_maintained_windows,aetherhub_gpu_setup_gui"},
		}
	}
	var inventory strings.Builder
	for _, b := range builds {
		p := filepath.Join(temp, b.name)
		c := exec.Command(goBin, "build", "-trimpath", "-buildvcs=false", "-ldflags="+b.flags, "-tags="+b.tags, "-o", p, b.target)
		c.Env = buildEnv("windows")
		c.Stderr = os.Stderr
		if e = c.Run(); e != nil {
			return e
		}
		binary, e := checkedSeedFile(temp, b.name, 20<<20)
		if e != nil {
			return e
		}
		if gui {
			if e = requireWindowsGUI(binary); e != nil {
				return fmt.Errorf("%s: %w", b.name, e)
			}
		}
		files = append(files, file{b.name, binary, 0755})
	}
	if gui {
		for _, f := range files {
			fmt.Fprintf(&inventory, "%x  %s\n", sha256.Sum256(f.data), f.name)
		}
		files = append(files, file{"INTERNAL-PACKAGE.SHA256", []byte(inventory.String()), 0644})
	}
	archive, e := pack("windows", files)
	if e != nil {
		return e
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(archive))
	metadata := struct {
		Version, Purpose, Filename, SHA256, SeedSHA256 string
		SizeBytes                                      int
	}{version, "maintained Windows internal QA only; not cleared for distribution", name, digest, sum, len(archive)}
	if gui {
		metadata.Version = "0.2.0-internal-cuda-gui"
		metadata.Purpose = "Windows graphical setup + CUDA Node; private QA only; NOT APPROVED FOR PUBLICATION"
	}
	body, e := json.MarshalIndent(metadata, "", "  ")
	if e != nil {
		return e
	}
	p := filepath.Join(out, name)
	if e = exclusiveWrite(p, archive); e != nil {
		return e
	}
	if e = exclusiveWrite(filepath.Join(out, metadataName), append(body, '\n')); e != nil {
		_ = os.Remove(p)
		return e
	}
	fmt.Printf("%s  %s (%d bytes; internal QA only)\n", digest, name, len(archive))
	return nil
}
