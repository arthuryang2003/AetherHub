package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// Set by the packer to SHA-256(raw seed.sha256). No override at runtime.
var seedManifestSHA string

const manifestName = "seed.sha256"

var seedInventory = []string{
	"NOTICE.md",
	"aetherhub-media.exe",
	"engine/assets/avatar.json",
	"engine/engine.py",
	"engine/sidecar.py",
	"engine/upstream/LICENSE",
	"engine/upstream/avatars/base_avatar.py",
	"engine/upstream/registry.py",
	"engine/upstream/tts/base_tts.py",
	"engine/upstream/utils/image.py",
	"engine/upstream/utils/logger.py",
	"extract_espeak_windows.py",
	"notes/NODE_SIDECAR.md",
	"notes/UPSTREAM.md",
	"renderer/avatar.exe",
}

type seedFile struct{ name, digest string }

func validDigest(s string) bool {
	if len(s) != sha256.Size*2 || s != strings.ToLower(s) {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func parseSeedManifest(raw []byte, pin string) ([]seedFile, error) {
	if len(raw) == 0 || len(raw) > 8192 || !validDigest(pin) || fmt.Sprintf("%x", sha256.Sum256(raw)) != pin {
		return nil, fmt.Errorf("missing or invalid embedded media-kit manifest digest")
	}
	lines := strings.Split(string(raw), "\n")
	if len(lines) != len(seedInventory)+1 || lines[len(lines)-1] != "" {
		return nil, fmt.Errorf("invalid media-kit manifest record count or newline")
	}
	entries := make([]seedFile, 0, len(seedInventory))
	for i, path := range seedInventory {
		digest, name, ok := strings.Cut(lines[i], "  ")
		if !ok || !validDigest(digest) || name != path || !safeRelative(name) {
			return nil, fmt.Errorf("invalid media-kit manifest path or digest at record %d", i+1)
		}
		entries = append(entries, seedFile{name, digest})
	}
	return entries, nil
}
