//go:build windows && amd64

package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

func writeFixture(t *testing.T, name string, data []byte) {
	t.Helper()
	if err := os.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func buildFixture(t *testing.T, dir, name, tag, mode string) command {
	t.Helper()
	writeFixture(t, filepath.Join(dir, "go.mod"), []byte("module aetherhub/node\n\ngo 1.23.0\n"))
	writeFixture(t, filepath.Join(dir, "main.go"), []byte(fmt.Sprintf("package main\nfunc main() { println(%q) }\n", name)))
	pkg := filepath.Join(dir, name+".exe")
	goBin := filepath.Join(runtime.GOROOT(), "bin", "go.exe")
	cmd := exec.Command(goBin, "build", "-trimpath", "-buildvcs=false", "-tags", tag, "-ldflags", mode, "-o", pkg, ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local", "CGO_ENABLED=0", "GOOS=windows", "GOARCH=amd64", "GOWORK=off", "GOENV=off", "GOFLAGS=", "GOPROXY=off", "GOSUMDB=off", "GOVCS=*:off")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build local synthetic GUI: %v\n%s", err, b)
	}
	return packagePin(t, pkg)
}

func packagePin(t *testing.T, pkg string) command {
	t.Helper()
	b, err := os.ReadFile(pkg)
	if err != nil {
		t.Fatal(err)
	}
	return command{operation: "install", pkg: pkg, pin: pin{size: int64(len(b)), hash: sha256.Sum256(b)}}
}

func assertPin(t *testing.T, exe string, expected pin) {
	t.Helper()
	if got, err := owned(exe); err != nil || got != expected {
		t.Fatalf("not the expected owned build: got %+v, %v; want %+v", got, err, expected)
	}
}

func TestNativeLifecycleScratchOnly(t *testing.T) {
	const tag = "aetherhub_node_gui"
	const gui = "-H windowsgui -s -w"
	build := t.TempDir()
	first := buildFixture(t, build, "sample-first", tag, gui)
	second := buildFixture(t, build, "sample-second", tag, gui)
	console := buildFixture(t, build, "sample-console", tag, "-s -w")
	otherProfile := buildFixture(t, build, "sample-other-profile", tag+",not_base", gui)
	const origin = "[ZoneTransfer]\r\nZoneId=3\r\n"
	if err := writeStream(first.pkg+zoneStream, []byte(origin)); err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	app := filepath.Join(base, "AetherHub", "NodeBaseApp")
	exe := filepath.Join(app, exeName)
	config := filepath.Join(base, "AetherHubNode")
	if err := os.Mkdir(config, 0700); err != nil {
		t.Fatal(err)
	}
	credential := filepath.Join(config, "node-auth.v1")
	writeFixture(t, credential, []byte("synthetic retained account marker"))
	login := &testLoginStore{}
	apply := func(base string, c command) (string, error) { return applyWithLogin(base, c, login) }
	assertNoStage := func() {
		t.Helper()
		matches, err := filepath.Glob(filepath.Join(app, ".node-base-stage-*"))
		if err != nil || len(matches) != 0 {
			t.Fatalf("unexpected staged files: %v, %v", matches, err)
		}
	}
	wantFail := func(c command) {
		t.Helper()
		if _, err := apply(base, c); err == nil {
			t.Fatalf("unexpected %s success", c.operation)
		} else {
			t.Logf("expected %s refusal: %v", c.operation, err)
		}
		assertNoStage()
	}
	t.Run("refuse wrong pin and non-base binaries", func(t *testing.T) {
		bad := first
		bad.pin.hash[0] ^= 1
		wantFail(bad)
		bad = first
		bad.pin.size--
		wantFail(bad)
		wantFail(console)
		wantFail(otherProfile)
		if _, err := os.Stat(exe); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected activation: %v", err)
		}
	})
	t.Run("foreign filename not overwritten or removed", func(t *testing.T) {
		b := []byte("not a setup-owned app")
		writeFixture(t, exe, b)
		wantFail(first)
		update := second
		update.operation = "update"
		wantFail(update)
		wantFail(command{operation: "uninstall"})
		if found, err := os.ReadFile(exe); err != nil || !bytes.Equal(found, b) {
			t.Fatalf("foreign content changed: %q, %v", found, err)
		}
		if err := os.Remove(exe); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("install update with live refusal and reviewed rollback", func(t *testing.T) {
		got, err := apply(base, first)
		if err != nil || got != exe {
			t.Fatalf("install %q: %v", got, err)
		}
		assertPin(t, exe, first.pin)
		if b, err := readStream(exe+zoneStream, maxZone); err != nil || string(b) != origin {
			t.Fatalf("Windows origin classification not retained: %q, %v", b, err)
		}
		lock, release, err := lifecycleLock(base, false)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		defer lock.Close()
		update := second
		update.operation = "update"
		wantFail(update)
		wantFail(command{operation: "uninstall"})
		if err := lock.Close(); err != nil {
			t.Fatal(err)
		}
		assertPin(t, exe, first.pin)
		// A separate process or OS can hold the image even after the GUI lease.
		// Opening without SHARE_DELETE natively simulates that final rename failure.
		image, err := openPlain(exe, false, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, syscall.OPEN_EXISTING)
		if err != nil {
			t.Fatal(err)
		}
		defer image.Close()
		wantFail(update)
		if err := image.Close(); err != nil {
			t.Fatal(err)
		}
		assertPin(t, exe, first.pin)
		if _, err := apply(base, update); err != nil {
			t.Fatalf("update: %v", err)
		}
		assertPin(t, exe, second.pin)
		rollback := first
		rollback.operation = "rollback"
		if _, err := apply(base, rollback); err != nil {
			t.Fatalf("rollback: %v", err)
		}
		assertPin(t, exe, first.pin)
		assertNoStage()
	})
	t.Run("uninstall only owned binary", func(t *testing.T) {
		other := filepath.Join(app, "unrelated.txt")
		writeFixture(t, other, []byte("unrelated"))
		if _, err := apply(base, command{operation: "uninstall"}); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(exe); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("owned binary still present: %v", err)
		}
		for file, expected := range map[string]string{credential: "synthetic retained account marker", other: "unrelated", filepath.Join(config, "base-lifecycle.lock"): ""} {
			if got, err := os.ReadFile(file); err != nil || string(got) != expected {
				t.Fatalf("retained file changed: %v", err)
			}
		}
	})
}

func TestHardLinkedLifecycleLockRefused(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "AetherHubNode")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(base, "unrelated")
	writeFixture(t, foreign, []byte("unrelated"))
	if err := os.Link(foreign, filepath.Join(dir, "base-lifecycle.lock")); err != nil {
		t.Fatal(err)
	}
	if f, release, err := lifecycleLock(base, true); err == nil {
		f.Close()
		release()
		t.Fatal("hard-linked lock accepted")
	}
	if b, err := os.ReadFile(foreign); err != nil || string(b) != "unrelated" {
		t.Fatalf("linked file changed: %v", err)
	}
}

func TestArgumentAndPathPolicy(t *testing.T) {
	for _, args := range [][]string{
		{"uninstall"}, {"uninstall", "--remove-local-credentials"}, {"uninstall", "--keep-account-data=false"},
		{"install", "--launch-at-login"}, {"install", "--shortcut"}, {"uninstall", "--keep-account-data", "--keep-account-data"},
		{"install", "--package", `C:\x.exe`, "--size", "0", "--sha256", strings.Repeat("f", 64)},
	} {
		if _, err := parse(args); err == nil {
			t.Fatalf("unexpectedly parsed %v", args)
		}
	}
	if _, err := parse([]string{"install", "--package", `C:\with a space\x.exe`, "--size", "40", "--sha256", strings.Repeat("f", 64)}); err != nil {
		t.Fatal(err)
	}
	if _, err := parse([]string{"uninstall", "--keep-account-data"}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{`\\server\share\x`, `\\?\C:\x`, `C:relative`, `C:\a\..\x`, `C:\x:stream`, `C:\x.`, `C:\x `, `C:\NUL.exe`} {
		if _, _, err := localPath(path); err == nil {
			t.Fatalf("unsafe path accepted: %q", path)
		}
	}
}

func TestOfficialGUIWhenSupplied(t *testing.T) {
	pkg := os.Getenv("SETUP_BASE_TEST_REAL_GUI")
	if pkg == "" {
		t.Skip("no separate runtime GUI candidate supplied")
	}
	base := t.TempDir()
	login := &testLoginStore{}
	exe, err := applyWithLogin(base, packagePin(t, pkg), login)
	if err != nil {
		t.Fatal(err)
	}
	assertPin(t, exe, packagePin(t, pkg).pin)
	if _, err := applyWithLogin(base, command{operation: "uninstall"}, login); err != nil {
		t.Fatal(err)
	}
}
