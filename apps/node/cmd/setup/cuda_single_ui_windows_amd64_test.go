//go:build aetherhub_maintained_windows && aetherhub_gpu_setup_gui && aetherhub_cuda_single_setup

package main

import (
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"
)

func testCUDASingleWindow(t *testing.T, cfg cudaSingleUI) *cudaSingleWindow {
	t.Helper()
	runtime.LockOSThread()
	t.Cleanup(runtime.UnlockOSThread)
	a, err := gpuLoadWin()
	if err != nil {
		t.Fatal(err)
	}
	s := newCUDASingleWindow(a, cfg)
	cleanup, err := s.open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	return s
}

func (s *cudaSingleWindow) testCommand(id, h uintptr) {
	s.win.send.Call(s.window, gpuWMCommand, id, h)
}

func (s *cudaSingleWindow) testCheck(id, h, checked uintptr) {
	s.win.send.Call(h, gpuBMSetCheck, checked, 0)
	s.testCommand(id, h)
}

func TestCUDASingleHiddenInstallAndLaunch(t *testing.T) {
	calls := make(chan string, 10)
	release := make(chan struct{})
	// The text exceeds the common Win32 edit-control default limit; the UI
	// must display it in full, including the final pin and prerequisite text.
	terms := strings.Repeat("合成条款：本段不是实际许可。🧪\n", 2500)
	s := testCUDASingleWindow(t, cudaSingleUI{
		Review:    terms + gpuSetupNotice(),
		Install:   func() error { calls <- "install"; <-release; return nil },
		Rollback:  func() error { calls <- "rollback"; return nil },
		Uninstall: func() error { calls <- "uninstall"; return nil },
		Launch:    func() error { calls <- "launch"; return nil },
	})
	defer close(release)
	if !s.win.matchesText(s.review, strings.ReplaceAll(terms, "\n", "\r\n")+gpuSetupNotice()) ||
		!s.win.matchesText(s.status, cudaUIReady) {
		t.Fatal("the full combined disclosure and ready text must be displayed")
	}
	s.win.send.Call(s.review, 0x0102 /* WM_CHAR */, 'X', 0)
	if !s.win.matchesText(s.review, s.notice) {
		t.Fatal("the review must be read-only")
	}
	if s.checked(s.localTerms) || s.checked(s.download) || s.checked(s.rollbackTerms) || s.permitted(cudaUILaunchID) {
		t.Fatal("fresh UI must not preselect consent or permit launch")
	}
	s.testCommand(cudaUILaunchID, s.launch)
	s.testCheck(cudaUIDownloadID, s.download, 1)
	s.testCommand(cudaUIInstallID, s.install)
	s.testCheck(cudaUIDownloadID, s.download, 0)
	s.testCheck(cudaUILocalID, s.localTerms, 1)
	s.testCommand(cudaUIInstallID, s.install)
	s.testCheck(cudaUIDownloadID, s.download, 1)
	s.testCommand(cudaUIInstallID, s.rollback)
	s.win.showText(s.review, "truncated review")
	s.testCommand(cudaUIInstallID, s.install)
	s.win.showText(s.review, s.notice)
	s.testCommand(cudaUIRollbackID, s.rollback)
	if s.active != 0 || len(calls) != 0 || !s.permitted(cudaUIInstallID) {
		t.Fatal("install requires the real install command, both consents and exact review; rollback uses neither install checkbox")
	}
	s.testCommand(cudaUIInstallID, s.install)
	s.testCommand(cudaUIInstallID, s.install)
	s.testCommand(cudaUILaunchID, s.launch)
	s.testCommand(cudaUICloseID, s.closeButton)
	s.win.send.Call(s.window, gpuWMClose, 0, 0)
	if s.window == 0 || s.active != cudaUIInstallID || !s.win.matchesText(s.status, cudaUIWait) {
		t.Fatal("an active transaction must block duplicate actions and closing")
	}
	select {
	case got := <-calls:
		if got != "install" {
			t.Fatalf("expected install, got %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("install callback did not run")
	}
	release <- struct{}{}
	s.worker.Wait()
	s.refresh()
	if len(calls) != 0 || s.permitted(cudaUIInstallID) || s.permitted(cudaUIRollbackID) || !s.permitted(cudaUILaunchID) || !s.win.matchesText(s.status, cudaUIInstallOK) {
		t.Fatal("success did not enable only explicit launch with fresh consent required for another install")
	}
	s.testCommand(cudaUILaunchID, s.launch)
	s.worker.Wait()
	s.refresh()
	if len(calls) != 1 || <-calls != "launch" || !s.win.matchesText(s.status, cudaUILaunchOK) {
		t.Fatal("explicit launch must use only the launch callback")
	}
}

func TestCUDASingleHiddenRollbackUninstallAndFailure(t *testing.T) {
	calls := make(chan string, 10)
	s := testCUDASingleWindow(t, cudaSingleUI{
		Review:    "合成条款\r\n" + gpuSetupNotice(),
		Install:   func() error { calls <- "install"; return errors.New("synthetic private path and token\x00") },
		Rollback:  func() error { calls <- "rollback"; return nil },
		Uninstall: func() error { calls <- "uninstall"; return nil },
		Launch:    func() error { calls <- "launch"; return nil },
	})
	finish := func(want, status string) {
		t.Helper()
		s.worker.Wait()
		s.refresh()
		if len(calls) != 1 || <-calls != want || !s.win.matchesText(s.status, status) {
			t.Fatalf("expected only %s and the fixed status text", want)
		}
	}
	s.testCheck(cudaUIRollbackTermsID, s.rollbackTerms, 1)
	s.testCommand(cudaUIInstallID, s.install)
	if s.active != 0 || s.checked(s.download) {
		t.Fatal("rollback consent cannot authorize install or download")
	}
	s.testCommand(cudaUIRollbackID, s.rollback)
	finish("rollback", cudaUIRollbackOK)
	if s.checked(s.rollbackTerms) || !s.permitted(cudaUILaunchID) {
		t.Fatal("rollback must consume its separate consent and only enable launch")
	}
	s.testCheck(cudaUILocalID, s.localTerms, 1)
	s.testCheck(cudaUIDownloadID, s.download, 1)
	s.testCommand(cudaUIInstallID, s.install)
	finish("install", cudaUIInstallErr)
	if s.permitted(cudaUILaunchID) || s.permitted(cudaUIInstallID) {
		t.Fatal("failed mutating operation must invalidate launch and require fresh consent")
	}
	s.testCheck(cudaUIRollbackTermsID, s.rollbackTerms, 1)
	s.testCommand(cudaUIRollbackID, s.rollback)
	finish("rollback", cudaUIRollbackOK)
	var confirmations int
	s.confirmUninstall = func() bool {
		confirmations++
		if !s.confirming || s.checked(s.localTerms) || s.checked(s.download) || s.checked(s.rollbackTerms) {
			t.Fatal("uninstall confirmation must be isolated from all prior consent")
		}
		// Simulate messages being dispatched by the modal prompt's message loop.
		s.testCommand(cudaUIUninstallID, s.uninstall)
		s.testCommand(cudaUIRollbackID, s.rollback)
		s.testCommand(cudaUICloseID, s.closeButton)
		return confirmations == 2
	}
	s.testCheck(cudaUIRollbackTermsID, s.rollbackTerms, 1)
	s.testCommand(cudaUIUninstallID, s.uninstall)
	if confirmations != 1 || s.window == 0 || s.active != 0 || len(calls) != 0 || s.checked(s.rollbackTerms) || !s.permitted(cudaUILaunchID) {
		t.Fatal("declined uninstall must not invoke callbacks or reuse consent")
	}
	s.testCommand(cudaUIUninstallID, s.uninstall)
	finish("uninstall", cudaUIUninstallOK)
	if confirmations != 2 || s.permitted(cudaUILaunchID) {
		t.Fatal("confirmed uninstall must not activate launch")
	}
}

func TestCUDASingleHiddenCloseWithoutAction(t *testing.T) {
	calls := make(chan struct{}, 4)
	callback := func() error { calls <- struct{}{}; return nil }
	s := testCUDASingleWindow(t, cudaSingleUI{
		Review: "合成条款\r\n" + gpuSetupNotice(), Install: callback, Rollback: callback, Uninstall: callback, Launch: callback,
	})
	s.testCheck(cudaUILocalID, s.localTerms, 1)
	s.testCheck(cudaUIDownloadID, s.download, 1)
	s.testCheck(cudaUIRollbackTermsID, s.rollbackTerms, 1)
	s.testCommand(cudaUICloseID, s.closeButton)
	s.worker.Wait()
	if s.window != 0 || len(calls) != 0 {
		t.Fatal("consent checkboxes and close must not trigger any operation")
	}
}

func TestCUDASingleRejectsInvalidReview(t *testing.T) {
	for _, review := range []string{"", "\n \t", "text\x00hidden", "bad\xff", strings.Repeat("字", cudaUIReviewLimit+1)} {
		s := newCUDASingleWindow(nil, cudaSingleUI{Review: review})
		if cleanup, err := s.open(); cleanup != nil || !errors.Is(err, errGPUWindow) {
			t.Fatal("invalid review must fail before window creation")
		}
	}
}
