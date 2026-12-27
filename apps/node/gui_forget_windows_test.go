//go:build windows && aetherhub_node_gui

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

func TestGUILocalForgetPolicy(t *testing.T) {
	cases := []struct {
		name           string
		configure      func(*guiState)
		begin, confirm bool
	}{
		{"paired", func(s *guiState) { s.pairStatus = "paired" }, true, false},
		{"unreadable or invalid", func(s *guiState) { s.pairStatus = "" }, true, false},
		{"unpaired", func(s *guiState) { s.pairStatus = "unpaired" }, false, false},
		{"deliberate confirm", func(s *guiState) { s.confirmForgetLocal = true }, false, true},
		{"unpaired before confirm", func(s *guiState) { s.pairStatus, s.confirmForgetLocal = "unpaired", true }, false, false},
		{"server revoke warning", func(s *guiState) { s.confirmLogout = true }, false, false},
		{"hidden tray", func(s *guiState) { s.tray.hidden = true }, false, false},
		{"closing", func(s *guiState) { s.closing = true }, false, false},
		{"live code", func(s *guiState) { s.pairingCode = "synthetic" }, false, false},
		{"expired context", func(s *guiState) {
			var cancel context.CancelFunc
			s.ctx, cancel = context.WithCancel(s.ctx)
			cancel()
		}, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newGUIState(context.Background(), nil)
			s.pairStatus = "paired"
			tc.configure(s)
			if got := s.canBeginLocalForget(); got != tc.begin {
				t.Errorf("can begin = %v; want %v", got, tc.begin)
			}
			if got := s.canConfirmLocalForget(); got != tc.confirm {
				t.Errorf("can confirm = %v; want %v", got, tc.confirm)
			}
			if !tc.begin && !tc.confirm {
				// These commands must return without touching native APIs or credentials.
				s.command(guiIDForgetLocal)
				s.command(guiIDConfirmForgetLocal)
			}
		})
	}
	for _, op := range []guiOperation{guiPairing, guiWorking, guiLoggingOut, guiMeasuring, guiTesting, guiForgettingLocal, guiCheckingCUDA} {
		s := newGUIState(context.Background(), nil)
		s.pairStatus, s.operation = "paired", op
		if s.canBeginLocalForget() || s.canConfirmLocalForget() {
			t.Errorf("operation %d incorrectly allowed local forget", op)
		}
		s.command(guiIDForgetLocal)
		s.command(guiIDConfirmForgetLocal)
		if s.operation != op || s.confirmForgetLocal {
			t.Errorf("operation %d was changed by a local forget command", op)
		}
	}
}

func TestGUILocalForgetHiddenScratch(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("the GUI supports Windows amd64 only")
	}
	// Every credential and lock path is confined to a fresh synthetic profile.
	// A zero-byte credential is invalid without invoking Windows DPAPI.
	t.Setenv("LOCALAPPDATA", t.TempDir())
	dir, err := privateDirNamed(endpointDirectory(guiProfileDirectory))
	if err != nil {
		t.Fatal(err)
	}
	credentialPath, preserved := filepath.Join(dir, credName), filepath.Join(dir, "unrelated-fixture")
	if err := os.WriteFile(credentialPath, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(preserved, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	a, err := guiLoadNative()
	if err != nil {
		t.Fatal(err)
	}
	var isEnabled *syscall.Proc
	if err := guiBindSystem(a, kernel32.NewProc("LoadLibraryExW"), "user32.dll", map[string]**syscall.Proc{"IsWindowEnabled": &isEnabled}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := newGUIState(ctx, a)
	defer close(s.done)
	class := guiWide("STATIC")
	// Real Win32 child controls, but this parent never has WS_VISIBLE and is
	// not connected to Explorer, a message loop, or an approval browser.
	s.window, _, _ = a.createWindow.Call(0, uintptr(unsafe.Pointer(class)), 0, guiWinStyle, 0, 0, 710, 630, 0, 0, a.module, 0)
	if s.window == 0 {
		t.Fatal("could not create hidden Win32 window")
	}
	defer a.destroyWindow.Call(s.window)
	if !s.createControls() {
		t.Fatal("could not create Win32 child controls")
	}
	click := func(id uint16) {
		t.Helper()
		s.windowProc(s.window, guiWMCommand, uintptr(id), s.buttons[id])
	}
	enabled := func(id uint16) bool {
		value, _, _ := isEnabled.Call(s.buttons[id])
		return value != 0
	}
	assertCredentialPresent := func() {
		t.Helper()
		if _, err := os.Stat(credentialPath); err != nil {
			t.Fatal("local credential was not preserved:", err)
		}
	}
	finish := func() guiEvent {
		t.Helper()
		select {
		case event := <-s.events:
			if !event.complete {
				t.Fatal("unexpected event from local-only credential operation")
			}
			s.handle(event)
			return event
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for local credential operation")
			return guiEvent{}
		}
	}
	s.refreshPaired()
	s.render()
	if s.pairStatus != "" || !enabled(guiIDForgetLocal) || enabled(guiIDConfirmForgetLocal) || enabled(guiIDPair) {
		t.Fatal("invalid credential should permit only beginning local forget, not confirmation or pairing")
	}
	click(guiIDConfirmForgetLocal) // A posted confirmation without the first step must do nothing.
	if s.operation != guiIdle || s.confirmForgetLocal {
		t.Fatal("confirmation was accepted without the first step")
	}
	assertCredentialPresent()
	click(guiIDForgetLocal)
	click(guiIDForgetLocal) // Repeated initial command cannot confirm.
	if !s.confirmForgetLocal || s.operation != guiIdle || enabled(guiIDForgetLocal) || !enabled(guiIDConfirmForgetLocal) ||
		!enabled(guiIDCancelForgetLocal) || enabled(guiIDPair) || enabled(guiIDLogout) || enabled(guiIDTray) ||
		!strings.Contains(s.noteText, "不撤销旧设备的服务端授权") {
		t.Fatal("a distinct confirmation with cancel and the server warning is required")
	}
	assertCredentialPresent()
	click(guiIDCancelForgetLocal)
	if s.confirmForgetLocal || s.operation != guiIdle || !enabled(guiIDForgetLocal) || enabled(guiIDConfirmForgetLocal) {
		t.Fatal("cancel did not restore the prior local state")
	}
	assertCredentialPresent()

	lock, err := localNodeLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Close() })
	click(guiIDForgetLocal)
	click(guiIDConfirmForgetLocal)
	if s.operation != guiForgettingLocal || enabled(guiIDPair) || enabled(guiIDForgetLocal) || enabled(guiIDTray) {
		t.Fatal("local credential operation should block competing actions")
	}
	if finish().success || s.pairStatus != "" || enabled(guiIDPair) || !strings.Contains(s.noteText, "未确认") {
		t.Fatal("blocked local deletion was incorrectly reported successful")
	}
	assertCredentialPresent()
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	click(guiIDForgetLocal)
	click(guiIDConfirmForgetLocal)
	if !finish().success || s.operation != guiIdle || s.pairStatus != "unpaired" || enabled(guiIDPair) != !guiCUDAProfile ||
		enabled(guiIDForgetLocal) || s.pairingCode != "" || !strings.Contains(s.noteText, "未撤销服务端旧设备，也未发起配对") {
		t.Fatal("successful local forget must refresh to idle unpaired and require a separate explicit Pair command")
	}
	if _, err := os.Stat(credentialPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("fixture credential was not removed")
	}
	if b, err := os.ReadFile(preserved); err != nil || string(b) != "keep" {
		t.Fatal("local forget changed an unrelated fixture")
	}
}
