package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestLockedLinuxInstallerMakesNoChanges(t *testing.T) {
	offline := t.TempDir()
	bundle := t.TempDir()
	if e := activate(bundle, offline, reviewed); !errors.Is(e, errLocked) {
		t.Fatal("incomplete lock ignored", e)
	}
	if files, e := os.ReadDir(bundle); e != nil || len(files) != 0 {
		t.Fatal("locked installer wrote data", e, files)
	}
	if e := run([]string{"-download"}, new(bytes.Buffer)); e == nil {
		t.Fatal("unexpected network option")
	}
	if e := run([]string{"-offline", offline}, new(bytes.Buffer)); !errors.Is(e, errLocked) {
		t.Fatal("locked command path", e)
	}
}

func TestAtomicNoReplace(t *testing.T) {
	d := t.TempDir()
	f, e := openLocal(d, true)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	for _, name := range []string{"stage", "local-media"} {
		if e = os.Mkdir(filepath.Join(d, name), 0700); e != nil {
			t.Fatal(e)
		}
	}
	if e = atomicNew(f, "stage", "local-media"); !errors.Is(e, syscall.EEXIST) {
		t.Fatal("replaced active destination", e)
	}
	if e = os.Remove(filepath.Join(d, "local-media")); e != nil {
		t.Fatal(e)
	}
	if e = atomicNew(f, "stage", "local-media"); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(filepath.Join(d, "local-media")); e != nil {
		t.Fatal(e)
	}
}

func TestLocalPinnedInputGuards(t *testing.T) {
	d := t.TempDir()
	path := filepath.Join(d, "asset.tar.gz")
	out := filepath.Join(d, "output")
	bytes := []byte("AAAA")
	if e := os.WriteFile(path, bytes, 0600); e != nil {
		t.Fatal(e)
	}
	p := pin{"asset.tar.gz", 4, fmt.Sprintf("%x", sha256.Sum256(bytes))}
	if e := copyPinned(d, out, p, 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Remove(out); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(path, []byte("ZZZZ"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := copyPinned(d, out, p, 0600); e == nil {
		t.Fatal("accepted equal-size corrupt material")
	}
	if _, e := os.Lstat(out); !os.IsNotExist(e) {
		t.Fatal("bad pinned copy retained")
	}
	alias := filepath.Join(d, "alias")
	if e := os.Symlink(path, alias); e != nil {
		t.Fatal(e)
	}
	if f, e := openLocal(alias, false); e == nil {
		f.Close()
		t.Fatal("followed symlink")
	}
	if e := os.Link(path, filepath.Join(d, "hard")); e != nil {
		t.Fatal(e)
	}
	if f, e := openLocal(path, false); e == nil {
		f.Close()
		t.Fatal("accepted hardlink")
	}
}

func makeTar(t *testing.T, name string, kind byte, link string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "archive.tar.gz")
	f, e := os.Create(p)
	if e != nil {
		t.Fatal(e)
	}
	g := gzip.NewWriter(f)
	w := tar.NewWriter(g)
	var size int64
	if kind == tar.TypeReg {
		size = 1
	}
	if e = w.WriteHeader(&tar.Header{Name: name, Mode: 0755, Typeflag: kind, Linkname: link, Size: size}); e != nil {
		t.Fatal(e)
	}
	if size == 1 {
		if _, e = w.Write([]byte{'x'}); e != nil {
			t.Fatal(e)
		}
	}
	for _, c := range []interface{ Close() error }{w, g, f} {
		if e = c.Close(); e != nil {
			t.Fatal(e)
		}
	}
	return p
}

func TestTarRejectsLinksAndTraversal(t *testing.T) {
	for _, bad := range []struct {
		name string
		kind byte
		link string
	}{{"../file", tar.TypeReg, ""}, {"other/file", tar.TypeReg, ""}, {"voice/espeak-ng", tar.TypeSymlink, "/usr/bin/espeak-ng"}, {"voice/espeak-ng", tar.TypeLink, "voice/real"}} {
		d := t.TempDir()
		if e := tarBundle(makeTar(t, bad.name, bad.kind, bad.link), d, "voice", &limits{}); e == nil {
			t.Fatal("accepted invalid tar member", bad)
		}
	}
	d := t.TempDir()
	if e := tarBundle(makeTar(t, "voice/espeak-ng", tar.TypeReg, ""), d, "voice", &limits{}); e != nil {
		t.Fatal(e)
	}
	if s, e := os.Stat(filepath.Join(d, "voice/espeak-ng")); e != nil || s.Mode().Perm() != 0700 {
		t.Fatal("wrong regular executable mode", e)
	}
}

func TestWheelRejectsCaseAliasesAndPaths(t *testing.T) {
	for _, names := range [][]string{{"pack.py", "Pack.py"}, {"../outside"}, {"hooks.pth"}, {"something.data/scripts/run"}} {
		p := filepath.Join(t.TempDir(), "wheel.zip")
		f, e := os.Create(p)
		if e != nil {
			t.Fatal(e)
		}
		z := zip.NewWriter(f)
		for _, s := range names {
			w, e := z.Create(s)
			if e != nil {
				t.Fatal(e)
			}
			if _, e = w.Write([]byte("abc")); e != nil {
				t.Fatal(e)
			}
		}
		if e = z.Close(); e != nil {
			t.Fatal(e)
		}
		if e = f.Close(); e != nil {
			t.Fatal(e)
		}
		if e = unzip(p, t.TempDir(), "python/lib", &limits{}); e == nil {
			t.Fatal("accepted unsafe wheel", names)
		}
	}
}
