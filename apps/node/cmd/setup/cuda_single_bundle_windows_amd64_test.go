//go:build aetherhub_maintained_windows && aetherhub_gpu_setup_gui && aetherhub_cuda_single_setup

package main

import (
	"bytes"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func TestCUDASingleReviewStrict(t *testing.T) {
	valid := []byte("NOT APPROVED FOR PUBLICATION\n邮件 deepaifund@gmail.com\n")
	if !cudaTermsOK(valid) {
		t.Fatal("valid raw fixture terms rejected")
	}
	for _, invalid := range [][]byte{
		[]byte("missing publication poison deepaifund@gmail.com"),
		append([]byte{0xef, 0xbb, 0xbf}, valid...), append(bytes.Clone(valid), '\x00'), append(bytes.Clone(valid), 0xff),
		[]byte("NOT APPROVED FOR PUBLICATION\n未披露渠道\n"), []byte("NOT APPROVED FOR PUBLICATION\ndeepaifund@gmail.com\n\u202e"),
	} {
		if cudaTermsOK(invalid) {
			t.Fatal("unapproved terms accepted")
		}
	}
	sha := strings.Repeat("a", 64)
	for _, input := range []string{
		sha + "  ../x\n", sha + "  x\n" + sha + "  x\n", sha + "  A\n" + sha + "  a\n", sha + "  x\r\n", sha + "  x", sha + "  x:stream\n",
	} {
		if _, err := cudaInventory([]byte(input), strings.Count(input, "\n")); err == nil {
			t.Fatalf("unsafe inventory accepted: %q", input)
		}
	}
	if table, err := cudaInventory([]byte(sha+"  engine/file.dat\n"), 1); err != nil || table["engine/file.dat"] != sha {
		t.Fatal("canonical inventory rejected", err)
	}
	if b, err := loadCUDASingleBundle(nil); err == nil || b != nil {
		t.Fatal("missing embedded payload accepted")
	}
}

func TestCUDASingleNativeOriginScratch(t *testing.T) {
	src := filepath.Join(t.TempDir(), "setup.exe")
	if err := os.WriteFile(src, []byte("fixture only; never launched"), 0600); err != nil {
		t.Fatal(err)
	}
	if body, done, err := cudaReadOuterOrigin(src); err != nil || body != nil {
		t.Fatal("absence not preserved", err)
	} else {
		done()
	}
	mark := []byte("[ZoneTransfer]\r\nZoneId=4\r\nHostUrl=https://example.invalid/fixture\r\n")
	if err := cudaWriteOrigin(src, mark); err != nil {
		t.Fatal(err)
	}
	body, done, err := cudaReadOuterOrigin(src)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	if !bytes.Equal(body, mark) {
		t.Fatal("outer origin not byte-preserved")
	}
	for _, invalid := range []string{"", "[ZoneTransfer]\nZoneId=7", "[ZoneTransfer]\nZoneId=3\nZoneId=4", "ZoneId=3", "[ZoneTransfer]\nZoneId=3\x00"} {
		if _, err := cudaParseOrigin([]byte(invalid)); err == nil {
			t.Fatal("ambiguous zone accepted")
		}
	}
	for _, zone := range [][]byte{nil, []byte("[ZoneTransfer]\nZoneId=2\n"), mark} {
		root := t.TempDir()
		if err := os.Mkdir(filepath.Join(root, "python"), 0700); err != nil {
			t.Fatal(err)
		}
		seed, py := filepath.Join(root, "seed.exe"), filepath.Join(root, "python", "python.exe")
		for _, f := range []string{seed, py} {
			if err := os.WriteFile(f, []byte("test only"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if err := cudaMarkPreparedMedia(root, zone); err != nil {
			t.Fatal(err)
		}
		for name, expect := range map[string][]byte{seed: zone, py: []byte(cudaInternetZone)} {
			if name == py && bytes.Equal(zone, mark) {
				expect = mark
			}
			got, release, err := cudaReadOuterOrigin(name)
			if err != nil {
				t.Fatal(err)
			}
			release()
			if !bytes.Equal(got, expect) {
				t.Fatalf("incorrect inherited origin %q", got)
			}
		}
	}
}

func TestCUDASingleExactEmbeddedFixture(t *testing.T) {
	if cudaSingleEmbedded == nil {
		t.Skip("requires exact private embedded input, never invokes GUI entry")
	}
	b, err := loadCUDASingleBundle(cudaSingleEmbedded)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.active) != 1103 || !validDigest(b.release) || !cudaTermsOK(b.terms) || !strings.Contains(b.reviewText(), "71909745") {
		t.Fatal("bad review, digest, or activated inventory")
	}
	for _, a := range pythonAssets {
		if !strings.Contains(b.reviewText(), a.sha) || !strings.Contains(b.reviewText(), a.url) || !strings.Contains(b.reviewText(), a.name) {
			t.Fatal("disclosure lost asset pin")
		}
	}
	m := fstest.MapFS{}
	if err := fs.WalkDir(cudaSingleEmbedded, ".", func(name string, item fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !item.IsDir() {
			body, e := fs.ReadFile(cudaSingleEmbedded, name)
			if e != nil {
				return e
			}
			m[name] = &fstest.MapFile{Data: body}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{cudaTermsFile, "manifest.json", "media-kit/engine/sidecar.py", cudaOuterApp, "active.sha256"} {
		previous := m[file]
		m[file] = &fstest.MapFile{Data: []byte("tampered")}
		if _, err := loadCUDASingleBundle(m); err == nil {
			t.Fatal("tamper accepted", file)
		}
		m[file] = previous
	}
	m["lookalike.exe"] = &fstest.MapFile{Data: []byte("not an executable")}
	if _, err := loadCUDASingleBundle(m); err == nil {
		t.Fatal("unauthorized extra accepted")
	}
	delete(m, "lookalike.exe")
	if _, err := loadCUDASingleBundle(m); err != nil {
		t.Fatal("known exact bundle rejected in in-memory fixture", err)
	}
}

func TestCUDASingleCompleteOfflineSlot(t *testing.T) {
	media := os.Getenv("AETHERHUB_REVIEWED_CUDA_FIXTURE")
	if cudaSingleEmbedded == nil || media == "" {
		t.Skip("requires exact embedded inputs and reviewed inert media files")
	}
	b, err := loadCUDASingleBundle(cudaSingleEmbedded)
	if err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(t.TempDir(), "AetherHub", "CUDA")
	zone := []byte("[ZoneTransfer]\r\nZoneId=3\r\nHostUrl=https://example.invalid/review-fixture\r\n")
	build := func(stage string, mark func(string) error) error {
		root := filepath.Join(stage, "local-media")
		if err := filepath.WalkDir(media, func(path string, e fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(media, path)
			if err != nil {
				return err
			}
			out := filepath.Join(root, rel)
			if e.IsDir() {
				return os.Mkdir(out, 0700)
			}
			src, err := os.Open(path)
			if err != nil {
				return err
			}
			defer src.Close()
			info, err := src.Stat()
			if err != nil {
				return err
			}
			return writeExact(out, io.LimitReader(src, info.Size()), info.Size())
		}); err != nil {
			return err
		}
		return mark(root)
	}
	slots := cudaSlots{Base: base, Release: b.release, Verify: b.verifySlot,
		Prepare: func(stage string) error { return b.stage(stage, zone, build) }}
	if err := slots.Install(); err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(base, "A")
	if err := slots.Launch(func(path string) error {
		if path != filepath.Join(stage, cudaOuterApp) {
			t.Fatal("launch callback got an unexpected slot path")
		}
		return cudaCheckLaunchOrigin(path, zone) // deliberately never runs it
	}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{cudaOuterApp, "local-media/aetherhub-media.exe", "local-media/python/python.exe"} {
		seen, done, err := cudaReadOuterOrigin(filepath.Join(stage, filepath.FromSlash(path)))
		if err != nil {
			t.Fatal(err)
		}
		done()
		if !bytes.Equal(seen, zone) {
			t.Fatal("nested scope lost exact provenance", path)
		}
	}
	app := filepath.Join(stage, cudaOuterApp)
	if err := cudaCheckLaunchOrigin(app, zone); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(app + cudaZoneSuffix); err != nil {
		t.Fatal(err)
	}
	if err := cudaCheckLaunchOrigin(app, zone); err == nil {
		t.Fatal("stripped origin was accepted for launch")
	}
	if err := b.verifySlot(stage, strings.Repeat("a", 64)); err == nil {
		t.Fatal("unreviewed release slot accepted")
	}
	extra := filepath.Join(stage, "unowned.txt")
	if err := os.WriteFile(extra, []byte("leave"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := b.verifySlot(stage, b.release); err == nil {
		t.Fatal("foreign tree entry accepted")
	}
}
