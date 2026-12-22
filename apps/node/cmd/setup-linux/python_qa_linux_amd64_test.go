package main

import (
	"os"
	"path/filepath"
	"testing"
)

// Opt in to inert dependency QA only. Verifies/copies pins from existing
// local ext4 files, runs only package-local Python, never setup activation,
// eSpeak, sidecar launcher, driver or GPU.
func TestPinnedPythonOnlyOffline(t *testing.T) {
	inputs := os.Getenv("AETHERHUB_LINUX_PYTHON_INPUTS")
	if inputs == "" {
		t.Skip("exact pre-acquired Python/wheels not opted in")
	}
	parent := t.TempDir()
	kit := filepath.Join(parent, "kit")
	work := filepath.Join(parent, "work")
	for _, p := range []string{kit, work} {
		if e := os.Mkdir(p, 0700); e != nil {
			t.Fatal(e)
		}
	}
	caps := &limits{}
	for i, p := range append([]pin{reviewed.python}, reviewed.wheels...) {
		path := filepath.Join(work, p.name)
		if e := copyPinned(inputs, path, p, 0600); e != nil {
			t.Fatal(e)
		}
		if i == 0 {
			if e := tarBundle(path, kit, "python", caps); e != nil {
				t.Fatal(e)
			}
		} else if e := unzip(path, filepath.Join(kit, "python/lib/python3.12/site-packages"), "python/lib/python3.12/site-packages", caps); e != nil {
			t.Fatal(e)
		}
	}
	if e := filepath.WalkDir(kit, func(path string, f os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if f.Type()&os.ModeSymlink != 0 {
			t.Fatalf("link under staged kit: %s", path)
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	if e := checkPython(kit, work); e != nil {
		t.Fatal(e)
	}
}
