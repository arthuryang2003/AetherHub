package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSeedManifestPinnedInventory(t *testing.T) {
	var b strings.Builder
	for _, name := range seedInventory {
		fmt.Fprintf(&b, "%064x  %s\n", 5, name)
	}
	raw := []byte(b.String())
	pin := fmt.Sprintf("%x", sha256.Sum256(raw))
	if files, err := parseSeedManifest(raw, pin); err != nil || len(files) != len(seedInventory) {
		t.Fatalf("files=%v err=%v", files, err)
	}
	if _, err := parseSeedManifest(raw, ""); err == nil {
		t.Fatal("unbound manifest accepted")
	}
	if _, err := parseSeedManifest(append(append([]byte{}, raw...), 'x'), pin); err == nil {
		t.Fatal("tampered manifest accepted")
	}
	for _, bad := range []string{
		strings.ReplaceAll(string(raw), "renderer/avatar.exe", "renderer/../avatar.exe"),
		strings.ReplaceAll(string(raw), "engine/engine.py", "engine/sidecar.py"),
		strings.ReplaceAll(string(raw), "aetherhub-media.exe", "AetherHub-Media.exe"),
		strings.ReplaceAll(string(raw), "\n", "\r\n"),
		strings.TrimSuffix(string(raw), "\n"),
	} {
		if _, err := parseSeedManifest([]byte(bad), fmt.Sprintf("%x", sha256.Sum256([]byte(bad)))); err == nil {
			t.Fatal("malformed manifest accepted")
		}
	}
}

type zipEntry struct {
	name  string
	mode  os.FileMode
	bytes string
}

func makeArchive(t *testing.T, entries ...zipEntry) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	for _, item := range entries {
		h := &zip.FileHeader{Name: item.name, Method: zip.Store}
		h.SetMode(item.mode)
		w, err := z.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(item.bytes)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRejectPathsAndArchiveCollisions(t *testing.T) {
	good := zipEntry{"safe/blob.txt", 0600, "test"}
	for _, target := range []string{"../escape", "safe/../../escape", `/absolute`, `C:/absolute`, `setup.exe:evil`, `safe\\escape`, "safe//item", "safe/./item", "safe/NUL.txt", "safe/Aux .txt", "path.", "safe/x ", "safe/COM1"} {
		t.Run(target, func(t *testing.T) {
			dest := t.TempDir()
			if err := unpackArchive(makeArchive(t, good, zipEntry{target, 0600, "x"}), dest, true, &archivePlan{}); err == nil {
				t.Fatal("unsafe path accepted")
			}
			if files, _ := os.ReadDir(dest); len(files) != 0 {
				t.Fatalf("bad archive wrote files: %v", files)
			}
		})
	}
	for _, entry := range []zipEntry{
		{"Safe/other", 0600, "x"}, {"safe/blob.txt", 0600, "x"}, {"safe", 0600, "x"},
		{"safe/blob.txt/child", 0600, "x"}, {"link", os.ModeSymlink | 0777, "safe/blob.txt"},
		{"unsafe.data/file", 0600, "x"}, {"startup.pth", 0600, "import x"},
	} {
		if err := unpackArchive(makeArchive(t, good, entry), t.TempDir(), true, &archivePlan{}); err == nil {
			t.Errorf("accepted %q", entry.name)
		}
	}
}

func TestArchiveLimitsAndSharedWheelLayout(t *testing.T) {
	good := zipEntry{"a/b.txt", 0600, "test"}
	p := &archivePlan{}
	dest := t.TempDir()
	if err := unpackArchive(makeArchive(t, good, zipEntry{"a/", os.ModeDir | 0700, ""}), dest, true, p); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(dest, "a", "b.txt")); err != nil || string(data) != "test" {
		t.Fatalf("data=%q err=%v", data, err)
	}
	if err := unpackArchive(makeArchive(t, zipEntry{"a/c.txt", 0600, "allowed"}), dest, true, p); err != nil {
		t.Fatal(err)
	}
	if err := unpackArchive(makeArchive(t, zipEntry{"A/d.txt", 0600, "case variation"}), dest, true, p); err == nil {
		t.Fatal("cross-wheel case alias accepted")
	}
	if err := unpackArchive(makeArchive(t, good), t.TempDir(), false, &archivePlan{bytes: maxArchiveBytes - 1}); err == nil {
		t.Fatal("expansion limit not enforced")
	}
}

func TestOnlyExactMaintainedOpenCVMemberCanExceedDefaultCap(t *testing.T) {
	const wheel = "opencv_python_headless-5.1.0.95-cp37-abi3-win_amd64.whl"
	if got := allowedExpandedMember(wheel, "cv2/cv2.pyd", 90035200, true, false); got != windowsSystemSpeech {
		t.Fatalf("incorrect active profile member decision: %v", got)
	}
	for _, b := range []struct {
		archive, name string
		size          uint64
		wheel, dir    bool
	}{
		{wheel, "CV2/cv2.pyd", 90035200, true, false}, {wheel, "cv2/cv2.pyd", 90035201, true, false}, {"x.whl", "cv2/cv2.pyd", 90035200, true, false}, {wheel, "cv2/cv2.pyd", 90035200, false, false}, {wheel, "cv2/cv2.pyd", 90035200, true, true},
	} {
		if allowedExpandedMember(b.archive, b.name, b.size, b.wheel, b.dir) {
			t.Fatalf("excess expansion accepted: %+v", b)
		}
	}
}

func TestExactDigestAndLength(t *testing.T) {
	data := []byte("asset")
	a := asset{name: "test", size: int64(len(data)), sha: fmt.Sprintf("%x", sha256.Sum256(data))}
	dest := filepath.Join(t.TempDir(), "test")
	if err := assetDigest(dest, bytes.NewReader(data), a); err != nil {
		t.Fatal(err)
	}
	if err := assetDigest(dest, bytes.NewReader(data), a); err == nil {
		t.Fatal("existing asset replaced")
	}
	for _, input := range []string{"as", "assets", "ASSET"} {
		if err := assetDigest(filepath.Join(t.TempDir(), "test"), strings.NewReader(input), a); err == nil {
			t.Fatalf("accepted %q", input)
		}
	}
}

func TestFixedDownloadPins(t *testing.T) {
	if total := downloadBytes(); total != expectedDownloadBytes {
		t.Fatalf("total %d", total)
	}
	for _, a := range pythonAssets {
		if _, err := pinnedHTTPS(a); err != nil || !validDigest(a.sha) {
			t.Fatalf("bad pin %v: %v", a, err)
		}
	}
	for _, url := range []string{"http://www.python.org/a", "https://www.python.org.evil.test/a", "https://www.python.org:443/a", "https://u@www.python.org/a", "https://www.python.org/a?", "https://www.python.org/a#x", "https://www.python.org/%61"} {
		if _, err := pinnedHTTPS(asset{name: "a", origin: "www.python.org", url: url}); err == nil {
			t.Errorf("accepted %s", url)
		}
	}
	if _, err := pinnedHTTPS(voiceMSI); err == nil {
		t.Fatal("voice MSI must not be downloaded by setup")
	}
}
