//go:build aetherhub_maintained_windows && aetherhub_gpu_setup_gui

package main

import (
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestGPUSetupNoticeMatchesMaintainedPins(t *testing.T) {
	notice := gpuSetupNotice()
	versions := []string{"3.13.17", "2.5.5", "5.1.0.95", "4.70.2", "0.4.6"}
	if len(pythonAssets) != len(versions) || !strings.Contains(notice, fmt.Sprintf("%d 字节", expectedDownloadBytes)) {
		t.Fatal("missing exact five-asset download total")
	}
	for i, a := range pythonAssets {
		block := fmt.Sprintf("%s\r\n版本：%s · %d 字节\r\nSHA-256: %s\r\n%s", a.name, versions[i], a.size, a.sha, a.url)
		if !strings.Contains(notice, block) {
			t.Errorf("missing complete notice for %s", a.name)
		}
	}
	for _, item := range []string{"NVIDIA", "sm_86", ".NET", "SAPI", "zh-CN"} {
		if !strings.Contains(notice, item) {
			t.Errorf("missing distinct prerequisite %s", item)
		}
	}
}

func gpuTestWindow(t *testing.T, apply func(options, io.Writer) error) *gpuSetup {
	t.Helper()
	runtime.LockOSThread()
	t.Cleanup(runtime.UnlockOSThread)
	a, err := gpuLoadWin()
	if err != nil {
		t.Fatal(err)
	}
	s := newGPUSetup(a, apply)
	cleanup, err := s.open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	return s
}

func (s *gpuSetup) testClick(id, control uintptr) {
	s.win.send.Call(s.window, gpuWMCommand, id, control)
}

func TestGPUSetupHiddenWindowDeclineDoesNotApply(t *testing.T) {
	for _, viaClose := range []bool{false, true} {
		t.Run(fmt.Sprintf("window-close=%t", viaClose), func(t *testing.T) {
			calls := make(chan options, 1)
			s := gpuTestWindow(t, func(o options, _ io.Writer) error { calls <- o; return nil })
			if !s.win.matchesText(s.review, s.notice) || !s.win.matchesText(s.status, gpuSetupReady) {
				t.Fatal("required text not available on hidden controls")
			}
			checked, _, _ := s.win.send.Call(s.consent, gpuBMGetCheck, 0, 0)
			if checked != 0 || s.canStart() {
				t.Fatal("consent must initially be unchecked and install unavailable")
			}
			// A direct click without checkbox consent cannot invoke the installer.
			s.testClick(gpuInstallID, s.start)
			// Checkbox alone still cannot invoke the installer, including on close.
			s.win.send.Call(s.consent, gpuBMSetCheck, 1, 0)
			s.testClick(gpuConsentID, s.consent)
			if !s.canStart() {
				t.Fatal("install should be available only after checkbox consent")
			}
			if viaClose {
				s.win.send.Call(s.window, gpuWMClose, 0, 0)
			} else {
				s.testClick(gpuCancelID, s.cancel)
			}
			s.worker.Wait()
			if s.window != 0 || s.tried || len(calls) != 0 {
				t.Fatal("cancel or window close must not apply")
			}
		})
	}
}

func TestGPUSetupHiddenWindowConsentUsesSingleFixedApply(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprintf("failure=%t", fail), func(t *testing.T) {
			calls := make(chan options, 4)
			release := make(chan struct{})
			s := gpuTestWindow(t, func(o options, log io.Writer) error {
				calls <- o
				<-release
				fmt.Fprintln(log, "Verifying synthetic")
				if fail {
					return errors.New("synthetic failure")
				}
				return nil
			})
			defer close(release)
			s.win.send.Call(s.consent, gpuBMSetCheck, 1, 0)
			s.testClick(gpuConsentID, s.consent)
			// Review mutation and a notification without the install-button handle
			// are both rejected, even if the checkbox is checked.
			s.win.showText(s.review, "incomplete review")
			s.testClick(gpuInstallID, s.start)
			s.win.showText(s.review, s.notice)
			s.testClick(gpuInstallID, 0)
			if s.tried {
				t.Fatal("invalid notice or command must not apply")
			}
			s.win.send.Call(s.consent, gpuBMSetCheck, 0, 0)
			s.testClick(gpuInstallID, s.start)
			if s.tried {
				t.Fatal("withdrawing consent must prevent apply")
			}
			s.win.send.Call(s.consent, gpuBMSetCheck, 1, 0)
			s.testClick(gpuConsentID, s.consent)
			s.testClick(gpuInstallID, s.start)
			s.testClick(gpuInstallID, s.start)
			s.win.send.Call(s.window, gpuWMClose, 0, 0)
			if s.window == 0 || !s.busy || s.canStart() {
				t.Fatal("active transaction must remain open and permit no duplicate start")
			}
			select {
			case got := <-calls:
				if got != (options{download: true, accept: true}) {
					t.Fatalf("got options %+v", got)
				}
			case <-time.After(time.Second):
				t.Fatal("explicit install click did not call the synthetic backend")
			}
			// Send instead of closing here: the deferred close also unblocks the
			// worker after t.Fatal, before the test window cleanup joins it.
			release <- struct{}{}
			s.worker.Wait()
			s.refresh()
			want := gpuSetupSuccess
			if fail {
				want = "安装未报告成功。安装程序不会覆盖现有 local-media。\r\nsynthetic failure"
			}
			s.testClick(gpuInstallID, s.start)
			if s.busy || s.canStart() || len(calls) != 0 || !s.win.matchesText(s.status, want) {
				t.Fatal("setup must show its actual result and require a fresh session for another attempt")
			}
		})
	}
}
