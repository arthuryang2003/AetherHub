package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestDownloadPreviewAndCLIConsent(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"-download"}, &out); err != nil {
		t.Fatal(err)
	}
	preview := []string{strconv.Itoa(expectedDownloadBytes), "No files downloaded"}
	if windowsSystemSpeech {
		preview = append(preview, "zh-CN")
	} else {
		preview = append(preview, "12765862")
	}
	for _, s := range preview {
		if !strings.Contains(out.String(), s) {
			t.Fatalf("preview lacks %q", s)
		}
	}
	bad := [][]string{{}, {"-accept"}, {"-offline", "x", "-download"}, {"-offline", "x", "-accept"}, {"-offline", "x", "-msi", "y"}, {"-download", "http://example.org"}}
	consent := []string{"-download", "-accept"}
	if !windowsSystemSpeech {
		bad = append(bad, consent)
		consent = []string{"-download", "-msi", "nonsense", "-accept"}
	} else {
		if strings.Contains(out.String(), "espeak") || strings.Contains(out.String(), "Pillow") {
			t.Fatal("historical media dependency exposed")
		}
		bad = append(bad, []string{"-download", "-msi", "nonsense", "-accept"})
	}
	for _, args := range bad {
		if _, err := parseOptions(args, io.Discard); err == nil {
			t.Fatalf("accepted invalid flags %v", args)
		}
	}
	if err := run(consent, errorWriter{}); err == nil || !strings.Contains(err.Error(), "display download notice") {
		t.Fatalf("download preview write failure not propagated: %v", err)
	}
}

func TestWindowsNativePathPreflight(t *testing.T) {
	if err := checkBundleLength(strings.Repeat("a", maxBundleUTF16)); err != nil {
		t.Fatal(err)
	}
	if err := checkBundleLength(strings.Repeat("a", maxBundleUTF16-1) + "\U0001f9ea"); err == nil {
		t.Fatal("a UTF-16 surrogate pair must count twice")
	}
}

type errorWriter struct{}

func (errorWriter) Write([]byte) (int, error) { return 0, errors.New("disk error") }

func TestPrivateStagingActivationDoesNotReplace(t *testing.T) {
	base := t.TempDir()
	if err := localACLVolume(base); err != nil {
		t.Fatalf("local test volume: %v", err)
	}
	stage, err := privateStage(base)
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(stage)
	_, closeStage, err := guarded(stage, true)
	if err != nil {
		t.Fatal(err)
	}
	defer closeStage()
	kit, active := filepath.Join(stage, "kit"), filepath.Join(base, "local-media")
	if err := os.Mkdir(kit, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(active, 0700); err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(active, "existing.txt")
	if err := os.WriteFile(probe, []byte("untouched"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := activateNew(kit, active); err == nil {
		t.Fatal("existing installation overwritten")
	}
	if data, err := os.ReadFile(probe); err != nil || string(data) != "untouched" {
		t.Fatalf("existing data altered %q %v", data, err)
	}
	if err := os.RemoveAll(active); err != nil {
		t.Fatal(err)
	}
	if err := activateNew(kit, active); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(kit); !os.IsNotExist(err) {
		t.Fatalf("staged kit retained or inaccessible: %v", err)
	}
}

func TestTreeRejectsExtrasAndHardlinks(t *testing.T) {
	base := t.TempDir()
	plain := filepath.Join(base, "engine")
	if err := os.Mkdir(plain, 0700); err != nil {
		t.Fatal(err)
	}
	item := filepath.Join(plain, "one.py")
	if err := os.WriteFile(item, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkTree(base, nameSet([]string{"engine/one.py"})); err != nil {
		t.Fatal(err)
	}
	if err := checkTree(base, nameSet([]string{"engine/ONE.py"})); err == nil {
		t.Fatal("case alias accepted")
	}
	if err := os.Link(item, filepath.Join(plain, "two.py")); err != nil {
		t.Fatal(err)
	}
	if err := checkTree(base, nameSet([]string{"engine/one.py", "engine/two.py"})); err == nil {
		t.Fatal("hardlinks accepted")
	}
	if err := checkTree(base, nameSet([]string{"engine/one.py"})); err == nil {
		t.Fatal("extra entry accepted")
	}
}
