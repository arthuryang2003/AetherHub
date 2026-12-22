//go:build windows && amd64

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

type testLoginStore struct {
	value                string
	present              bool
	reads, writes, drops int
	err                  error
}

func (s *testLoginStore) read() (string, bool, error) {
	s.reads++
	return s.value, s.present, s.err
}
func (s *testLoginStore) write(value string) error {
	s.writes++
	s.value, s.present = value, true
	return nil
}
func (s *testLoginStore) remove() error {
	s.drops++
	s.value, s.present = "", false
	return nil
}

func TestLoginIntentOwnValueOnly(t *testing.T) {
	value, err := loginCommand(`C:\Users\Test Person\AppData\Local`)
	if err != nil || value != `"C:\Users\Test Person\AppData\Local\AetherHub\NodeBaseApp\AetherHubNode.exe"` {
		t.Fatal("startup command not exact or unsafe", err)
	}
	for _, invalid := range []string{`\\remote\a`, `C:\x%TEMP%`, `C:\x"`, `C:\NUL.exe`, `C:\` + strings.Repeat("a", 250), "C:\\abc\nxy"} {
		if _, err := loginCommand(invalid); err == nil {
			t.Fatalf("unsafe startup accepted: %q", invalid)
		}
	}
	l := &testLoginStore{}
	if active, err := loginStatus(l, value); err != nil || active || l.writes+l.drops != 0 {
		t.Fatal("reading an absent startup changed state")
	}
	for _, enable := range []bool{true, true, false, false} {
		if err := updateLogin(l, value, enable); err != nil {
			t.Fatal(err)
		}
	}
	if l.writes != 1 || l.drops != 1 || l.present {
		t.Fatal("startup mutation is not explicit and idempotent")
	}
	l.value, l.present = value+" run", true
	for _, enable := range []bool{true, false} {
		if err := updateLogin(l, value, enable); !errors.Is(err, errLoginForeign) || !l.present || l.writes+l.drops != 2 {
			t.Fatal("foreign startup entry was changed")
		}
	}
}

func TestLoginInstallEnabledUninstallScratchOnly(t *testing.T) {
	pkg := os.Getenv("SETUP_BASE_TEST_REAL_GUI")
	if pkg == "" {
		t.Skip("no separate runtime GUI candidate supplied")
	}
	base := t.TempDir()
	c := packagePin(t, pkg)
	store := &testLoginStore{}
	if err := setLoginLaunchWithStore(base, true, store); err == nil || store.writes != 0 {
		t.Fatal("missing install enabled startup")
	}
	exe, err := applyWithLogin(base, c, store)
	if err != nil || store.present || store.writes+store.drops != 0 {
		t.Fatal("first install took unauthorized startup action", err)
	}
	if err := setLoginLaunchWithStore(base, true, store); err != nil || !store.present || store.writes != 1 {
		t.Fatal("explicit startup enable failed", err)
	}
	update := c
	update.operation = "update"
	if _, err := applyWithLogin(base, update, store); err != nil || !store.present || store.writes+store.drops != 1 {
		t.Fatal("update changed explicit startup selection", err)
	}
	foreign := &testLoginStore{value: `"C:\another.exe"`, present: true}
	if _, err := applyWithLogin(base, command{operation: "uninstall"}, foreign); !errors.Is(err, errLoginForeign) || foreign.drops != 0 {
		t.Fatal("uninstall changed an unrelated startup entry", err)
	}
	assertPin(t, exe, c.pin)
	image, err := openPlain(exe, false, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, syscall.OPEN_EXISTING)
	if err != nil {
		t.Fatal(err)
	}
	_, blocked := applyWithLogin(base, command{operation: "uninstall"}, store)
	_ = image.Close()
	if !errors.Is(blocked, errBinaryRetainedStartupOff) || store.present || store.drops != 1 {
		t.Fatal("uninstall did not report exact startup-off/file-held partial result", blocked)
	}
	assertPin(t, exe, c.pin)
	if _, err := applyWithLogin(base, command{operation: "uninstall"}, store); err != nil || store.present || store.drops != 1 {
		t.Fatal("uninstall did not clear only the owned startup before unlink", err)
	}
	if _, err := os.Stat(exe); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("uninstall did not remove app", err)
	}
	if _, err := os.Stat(filepath.Join(base, "AetherHubNode", "base-lifecycle.lock")); err != nil {
		t.Fatal("uninstall removed persistent lifecycle state", err)
	}
}
