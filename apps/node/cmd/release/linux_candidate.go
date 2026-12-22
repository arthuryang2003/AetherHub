package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
)

var errLinuxNotPublishable = errors.New("Linux installer candidate disabled: exact offline eSpeak runtime and native Linux acceptance unavailable; no archive or release manifest created")

// Linux x86-64 sm_86 WSL ABI-reviewed binaries only. This check never walks
// the seed directory, embeds third-party prerequisites or writes a package.
var nativeLinuxSeed = []struct{ rel, from, sha string }{
	{"aetherhub-media", "aetherhub-media-linux-amd64", "4c3ee094f7fd3b0def2dfa04a7d223ad14e1880de55181db2f535062e2244812"},
	{"renderer/avatar", "avatar-linux-sm86", "bd4f12e8a2376b921ae8dd5622ce848f60b1bda75a06c61900dc3727f86e5f49"},
}

func checkLinuxSeed(native, sources string, log io.Writer) error {
	if !filepath.IsAbs(native) || !filepath.IsAbs(sources) {
		return fmt.Errorf("absolute reviewed Linux seed and source roots required")
	}
	digests := map[string]string{}
	for _, n := range nativeLinuxSeed {
		data, e := checkedSeedFile(native, n.from, 8<<20)
		if e != nil {
			return e
		}
		if len(data) < 20 || string(data[:4]) != "\x7fELF" || data[4] != 2 || data[5] != 1 || data[18] != 0x3e || data[19] != 0 {
			return fmt.Errorf("not a Linux x86-64 ELF seed: %s", n.rel)
		}
		if fmt.Sprintf("%x", sha256.Sum256(data)) != n.sha {
			return fmt.Errorf("unreviewed Linux seed: %s", n.rel)
		}
		digests[n.rel] = n.sha
	}
	for _, n := range seedSource {
		if n.rel == "extract_espeak_windows.py" {
			continue
		}
		data, e := checkedSeedFile(sources, n.from, 160<<10)
		if e != nil {
			return e
		}
		if fmt.Sprintf("%x", sha256.Sum256(data)) != n.sha {
			return fmt.Errorf("unreviewed Linux engine/notice: %s", n.rel)
		}
		digests[n.rel] = n.sha
	}
	const linuxDocSHA = "87c649d37ae752420f37c0e64db7dc6ddee25608ff8a3d98b1a6fa5d56d4194c"
	note, e := checkedSeedFile(sources, "NODE_SIDECAR_LINUX.md", 160<<10)
	if e != nil {
		return e
	}
	if fmt.Sprintf("%x", sha256.Sum256(note)) != linuxDocSHA {
		return fmt.Errorf("unreviewed Linux ABI/voice notice")
	}
	digests["notes/LINUX.md"] = linuxDocSHA
	names := make([]string, 0, len(digests))
	for name := range digests {
		names = append(names, name)
	}
	sort.Strings(names)
	var m strings.Builder
	for _, name := range names {
		fmt.Fprintf(&m, "%s  %s\n", digests[name], name)
	}
	// A future packaging review may bind this digest to a fully approved Linux
	// setup command. Never produce candidate bytes from partial prerequisites.
	fmt.Fprintf(log, "Reviewed Linux build/ABI seed: %d files, manifest SHA-256 %x (no output files)\n", len(names), sha256.Sum256([]byte(m.String())))
	return errLinuxNotPublishable
}
