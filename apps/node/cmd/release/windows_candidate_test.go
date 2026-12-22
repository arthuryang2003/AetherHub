package main

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCandidateRejectsUnreviewedNativeSeed(t *testing.T) {
	d := t.TempDir()
	if e := os.WriteFile(filepath.Join(d, "aetherhub-media.exe"), []byte("not the reviewed binary"), 0600); e != nil {
		t.Fatal(e)
	}
	if files, sha, e := windowsSeed(d, d); e == nil || !strings.Contains(e.Error(), "unreviewed native seed") || files != nil || sha != "" {
		t.Fatalf("accepted invalid seed: files=%v sha=%q error=%v", files, sha, e)
	}
}

func TestCandidateCheckedReadRejectsOversizeFilesystemObjects(t *testing.T) {
	d := t.TempDir()
	for name, content := range map[string]string{"ordinary": "seed", "too-large": "this is too large"} {
		if e := os.WriteFile(filepath.Join(d, name), []byte(content), 0600); e != nil {
			t.Fatal(e)
		}
	}
	if data, e := checkedSeedFile(d, "ordinary", 4); e != nil || string(data) != "seed" {
		t.Fatalf("valid bounded file: %s %v", data, e)
	}
	if _, e := checkedSeedFile(d, "too-large", 4); e == nil {
		t.Fatal("unbounded file read succeeded")
	}
	if _, e := checkedSeedFile(d, ".", 64); e == nil {
		t.Fatal("directory accepted as seed file")
	}
	if e := os.Symlink(filepath.Join(d, "ordinary"), filepath.Join(d, "alias")); e == nil {
		if _, e := checkedSeedFile(d, "alias", 4); e == nil {
			t.Fatal("symbolic link accepted as seed file")
		}
	}
}

func TestCandidateZipDeterministicAllowlist(t *testing.T) {
	files := []file{{"aetherhub-setup.exe", []byte("setup fixture"), 0755}, {"media-kit/seed.sha256", []byte("seed manifest fixture"), 0644}}
	a, e := pack("windows", files)
	if e != nil {
		t.Fatal(e)
	}
	b, e := pack("windows", files)
	if e != nil || !bytes.Equal(a, b) {
		t.Fatal("zip not deterministic", e)
	}
	z, e := zip.NewReader(bytes.NewReader(a), int64(len(a)))
	if e != nil || len(z.File) != len(files) {
		t.Fatal("zip does not use exact file list", e)
	}
	for i, f := range z.File {
		if f.Name != files[i].name || f.Mode().Perm() != os.FileMode(files[i].mode) || !f.Mode().IsRegular() {
			t.Fatal("wrong archive member or type", f.Name)
		}
	}
}
