package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMaintainedPackRequiresExactSeedAndNoLegacyVoice(t *testing.T) {
	root := t.TempDir()
	var m strings.Builder
	for _, name := range maintainedSeedInventory {
		if strings.Contains(strings.ToLower(name), "espeak") || strings.Contains(strings.ToLower(name), "pillow") {
			t.Fatal("legacy runtime in maintained seed", name)
		}
		p := filepath.Join(root, filepath.FromSlash(name))
		if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
			t.Fatal(e)
		}
		data := []byte("review fixture for " + name)
		if strings.HasSuffix(name, ".exe") {
			data = append([]byte("MZ"+strings.Repeat("0", 62)), data...)
		}
		if e := os.WriteFile(p, data, 0600); e != nil {
			t.Fatal(e)
		}
		fmt.Fprintf(&m, "%x  %s\n", sha256.Sum256(data), name)
	}
	raw := []byte(m.String())
	if e := os.WriteFile(filepath.Join(root, "seed.sha256"), raw, 0600); e != nil {
		t.Fatal(e)
	}
	if _, _, e := reviewedMaintainedFiles(root, ""); e == nil {
		t.Fatal("unreviewed seed accepted")
	}
	want := fmt.Sprintf("%x", sha256.Sum256(raw))
	files, got, e := reviewedMaintainedFiles(root, want)
	if e != nil || got != want || len(files) != len(maintainedSeedInventory)+1 {
		t.Fatal("exact seed check failed", e)
	}
	if e = os.WriteFile(filepath.Join(root, "engine", "sidecar.py"), []byte("changed"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, _, e = reviewedMaintainedFiles(root, want); e == nil {
		t.Fatal("changed runtime bytes accepted")
	}
}
