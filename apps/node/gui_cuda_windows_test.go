//go:build windows && aetherhub_node_gui && aetherhub_node_internal_cuda

package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

func TestCUDAProfileHiddenWindow(t *testing.T) {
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
	s := newGUIState(context.Background(), a)
	defer close(s.done)
	class := guiWide("STATIC")
	s.window, _, _ = a.createWindow.Call(0, uintptr(unsafe.Pointer(class)), 0, guiWinStyle, 0, 0, 710, 630, 0, 0, a.module, 0)
	if s.window == 0 {
		t.Fatal("hidden window unavailable")
	}
	defer a.destroyWindow.Call(s.window)
	if !s.createControls() {
		t.Fatal("could not create controls")
	}
	click := func(id uint16) { s.windowProc(s.window, guiWMCommand, uintptr(id), s.buttons[id]) }
	enabled := func(id uint16) bool { n, _, _ := isEnabled.Call(s.buttons[id]); return n != 0 }
	finish := func() guiEvent {
		t.Helper()
		select {
		case ev := <-s.events:
			s.handle(ev)
			return ev
		case <-time.After(3 * time.Second):
			t.Fatal("timeout dispatching synthetic operation")
			return guiEvent{}
		}
	}
	s.pairStatus = "unpaired"
	s.render()
	if enabled(guiIDPair) || enabled(guiIDStart) || !enabled(guiIDCheckCUDA) || s.buttons[guiIDSelftest] != 0 {
		t.Fatal("initial GUI must require deliberate offline checking and cannot offer CPU work")
	}
	click(guiIDPair) // deliberately disabled; no external code path is taken
	click(guiIDStart)
	if s.operation != guiIdle {
		t.Fatal("not idle before deliberate check")
	}
	s.checkCUDA = func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
	click(guiIDCheckCUDA)
	if s.operation != guiCheckingCUDA || enabled(guiIDPair) || !enabled(guiIDCancel) {
		t.Fatal("check action unavailable or competing actions not blocked")
	}
	click(guiIDCancel)
	if finish().success || s.cudaVerified {
		t.Fatal("cancelled check became available")
	}
	s.checkCUDA = func(context.Context) error { return nil }
	click(guiIDCheckCUDA)
	if !finish().success || !s.cudaVerified || !enabled(guiIDPair) || enabled(guiIDStart) || s.operation != guiIdle {
		t.Fatal("offline check must enable pairing only; not start network work")
	}

	// Explicitly emulate an independently paired account; nobody clicks the
	// real pairing button while enabled and there is no transport in this test.
	s.pairStatus = "paired"
	s.render()
	if !enabled(guiIDStart) || enabled(guiIDPair) {
		t.Fatal("paired idle state does not require an explicit start")
	}
	s.runCUDA = func(_ context.Context, _ io.Writer) error { return errors.Join(errCUDAPreflight, errMedia) }
	click(guiIDStart)
	if s.operation != guiWorking || !strings.Contains(s.noteText, "尚未确认上线") {
		t.Fatal("started without waiting for real running acknowledgement")
	}
	if !finish().preflight || s.cudaVerified || enabled(guiIDStart) || !strings.Contains(s.noteText, "未改用 CPU") {
		t.Fatal("preflight failure did not block restart or clearly reject CPU fallback")
	}
	s.checkCUDA = func(context.Context) error { return errMediaUncertain }
	click(guiIDCheckCUDA)
	if !finish().uncertain || !s.cudaBlocked || enabled(guiIDCheckCUDA) || enabled(guiIDPair) || enabled(guiIDStart) {
		t.Fatal("uncertain cleanup did not lock out further CUDA actions")
	}
}

func TestCUDAWorkerPreflightOrdering(t *testing.T) {
	cases := []struct {
		name                   string
		prepare, probe         error
		cancel, launch, sealed bool
	}{
		{"inventory rejected", errMedia, nil, false, false, false},
		{"probe failed", nil, errMedia, false, false, false},
		{"cleanup uncertain", nil, errMediaUncertain, false, false, true},
		{"cancel during probe", nil, nil, true, false, false},
		{"verified", nil, nil, false, true, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			stage := 0
			closed := false
			err := runAfterCUDAPreflight(ctx, func(context.Context) (string, func(), error) {
				stage++
				if c.prepare != nil {
					return "", nil, c.prepare
				}
				return "reviewed-fixture", func() { closed = true }, nil
			}, func(_ context.Context, path string) error {
				if stage != 1 || path != "reviewed-fixture" || closed {
					t.Fatal("probe happened without protected verified media")
				}
				stage++
				if c.cancel {
					cancel()
				}
				return c.probe
			}, func(_ context.Context, path string) error {
				if stage != 2 || path != "reviewed-fixture" || closed {
					t.Fatal("worker happened before successful probe or without retained handles")
				}
				stage++
				return nil
			})
			if (stage == 3) != c.launch || (err == nil) != c.launch || errors.Is(err, errCUDAPreflight) == c.launch || errors.Is(err, errMediaUncertain) != c.sealed || closed != (c.prepare == nil) {
				t.Fatalf("stage=%d closed=%v err=%v", stage, closed, err)
			}
		})
	}
	if err := runNodeProfile(context.Background(), nil, credential{}, io.Discard, "fixture-exe", []string{gpuCapability, "cpu-summary-v1"}, false, true); !errors.Is(err, errMedia) {
		t.Fatal("CUDA-only run accepted CPU capabilities")
	}
}

func TestCUDAInventorySynthetic(t *testing.T) {
	fixture := []byte("not an executable; never launched")
	pin := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%x  aetherhub-media.exe\n", sha256.Sum256(fixture)))))
	for _, kind := range []string{"valid", "changed", "added", "missing", "hardlink"} {
		t.Run(kind, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "local-media")
			if err := os.Mkdir(root, 0700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, "aetherhub-media.exe")
			if kind != "missing" {
				if err := os.WriteFile(path, fixture, 0600); err != nil {
					t.Fatal(err)
				}
			}
			switch kind {
			case "changed":
				if err := os.WriteFile(path, []byte("changed fixture"), 0600); err != nil {
					t.Fatal(err)
				}
			case "added":
				if err := os.WriteFile(filepath.Join(root, "extra"), nil, 0600); err != nil {
					t.Fatal(err)
				}
			case "hardlink":
				if err := os.Link(path, filepath.Join(filepath.Dir(root), "other-link")); err != nil {
					t.Fatal(err)
				}
			}
			closeTree, err := verifyCUDAInventory(context.Background(), root, pin, 1)
			if kind != "valid" {
				if err == nil {
					closeTree()
					t.Fatal("tainted inventory was accepted")
				}
				if closeTree != nil {
					t.Fatal("tainted inventory returned a tree")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("change while held"), 0600); err == nil {
				closeTree()
				t.Fatal("verified executable permitted writing")
			}
			closeTree()
			if err := os.WriteFile(path, fixture, 0600); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCUDACredentialProfileIsolation(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	cpu, err := privateDir()
	if err != nil {
		t.Fatal(err)
	}
	gpu, err := privateDirNamed(endpointDirectory(guiProfileDirectory))
	if err != nil || cpu == gpu {
		t.Fatal("distinct credential directories required", err)
	}
	if guiPairVersion != "0.2.0" || baseGUIVersion == guiPairVersion {
		t.Fatal("incorrect distinct protocol identity")
	}
	cpuCred, gpuCred := testCred(), testCred()
	gpuCred.Token = "nkey_0123456789abcdef0123456789abcdef0123456789abcdef"
	if err := saveCredential(cpu, cpuCred); err != nil {
		t.Fatal(err)
	}
	if state, err := guiLocalStatus(); err != nil || state != "unpaired" {
		t.Fatal("CUDA adopted the CPU profile", err)
	}
	if err := saveCredential(gpu, gpuCred); err != nil {
		t.Fatal(err)
	}
	if state, err := guiLocalStatus(); err != nil || state != "paired" {
		t.Fatal("CUDA lost its own profile", err)
	}
	if err := guiForgetLocal(context.Background()); err != nil {
		t.Fatal(err)
	}
	if saved, err := loadCredential(cpu, time.Now()); err != nil || saved != cpuCred {
		t.Fatal("forget changed the base profile", err)
	}
	if state, err := guiLocalStatus(); err != nil || state != "unpaired" {
		t.Fatal("CUDA credential still available", err)
	}
}

func TestCUDAReviewedMediaInventory(t *testing.T) {
	root := os.Getenv("AETHERHUB_REVIEWED_CUDA_FIXTURE")
	if root == "" {
		t.Skip("optional already-verified offline extraction; no execution")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	closeTree, err := verifyCUDAInventory(ctx, root, cudaInventorySHA, cudaInventoryFiles)
	if err != nil {
		t.Fatal(err)
	}
	closeTree()
}
