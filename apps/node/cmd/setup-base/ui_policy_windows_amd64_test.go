//go:build windows && amd64 && aetherhub_setup_gui

package main

import (
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"
	"unsafe"
)

func uiTestInput() uiInput {
	return uiInput{path: `"C:\测试 路径\node.EXE"`, size: "1234", hash: strings.Repeat("aB", 32), trusted: true}
}

func TestSetupUIManualPolicy(t *testing.T) {
	for _, spec := range []struct {
		action uiAction
		op     string
	}{{uiInstall, "install"}, {uiUpdate, "update"}, {uiRollback, "rollback"}} {
		p, err := uiPrepare(spec.action, uiTestInput(), uiLoginState{}, nil)
		if err != nil || p.cmd.operation != spec.op || p.cmd.pkg != `C:\测试 路径\node.EXE` || p.cmd.pin.size != 1234 || p.cmd.pin.hash[0] != 0xab {
			t.Fatalf("%s: plan=%+v err=%v", spec.op, p, err)
		}
	}
	for _, f := range []func(*uiInput){
		func(in *uiInput) { in.trusted = false },
		func(in *uiInput) { in.hash = "" },
		func(in *uiInput) { in.hash = strings.Repeat("G", 64) },
		func(in *uiInput) { in.size = "+42" },
		func(in *uiInput) { in.size = "0" },
		func(in *uiInput) { in.size = "99999999999999999999999" },
		func(in *uiInput) { in.path = `\\server\share\node.exe` },
		func(in *uiInput) { in.path = `\\?\C:\node.exe` },
		func(in *uiInput) { in.path = `C:\a\..\node.exe` },
		func(in *uiInput) { in.path = `C:\a\node.exe:other` },
		func(in *uiInput) { in.path = `C:\CON.exe` },
		func(in *uiInput) { in.path = `C:\a\node.cmd` },
		func(in *uiInput) { in.path = `C:\a\node*.exe` },
		func(in *uiInput) { in.path = "C:\\a\\node\u202e.exe" },
	} {
		in := uiTestInput()
		f(&in)
		if _, err := uiPrepare(uiInstall, in, uiLoginState{}, nil); err == nil {
			t.Fatalf("invalid manual input was approved: %+v", in)
		}
	}
}

func TestSetupUIConsentAndBackendIsolation(t *testing.T) {
	const fakeBase = `C:\fake profile`
	if _, err := uiPrepare(uiUninstall, uiInput{}, uiLoginState{}, nil); err == nil {
		t.Fatal("uninstall lacked keep-data acknowledgment")
	}
	p, err := uiPrepare(uiUninstall, uiInput{keep: true}, uiLoginState{}, nil)
	if err != nil || !strings.Contains(p.question, "远程节点记录") {
		t.Fatalf("uninstall did not disclose account retention: %v", err)
	}
	baseReads, applies, logins := 0, 0, 0
	b := uiBackend{
		base: func() (string, error) { baseReads++; return fakeBase, nil },
		apply: func(base string, c command) (string, error) {
			applies++
			if base != fakeBase || c.operation != "uninstall" {
				t.Fatalf("unexpected backend operation: %q %+v", base, c)
			}
			return "", nil
		},
		login: func(string, bool) error { logins++; return nil },
	}
	if _, err := uiExecute(b, p, false); err != nil || baseReads != 0 || applies != 0 || logins != 0 {
		t.Fatalf("decline touched backend: %v / %d %d %d", err, baseReads, applies, logins)
	}
	if _, err := uiExecute(b, p, true); err != nil || baseReads != 1 || applies != 1 || logins != 0 {
		t.Fatalf("unexpected backend side effects: %v / %d %d %d", err, baseReads, applies, logins)
	}
}

func TestSetupUIBundleHasNoManualFallback(t *testing.T) {
	review := &setupBundleReview{Version: "0.0.0-test", Terms: "合成条款\nTest only.\r\nNot for release.", TermsSHA256: strings.Repeat("a", 64), PayloadSHA256: strings.Repeat("b", 64), PayloadSize: 100}
	if _, err := uiPrepare(uiInstall, uiTestInput(), uiLoginState{}, review); err == nil {
		t.Fatal("manual evidence substituted for exact bundle consent")
	}
	in := uiInput{path: `C:\rejected-override.exe`, hash: "ignored", termsAccepted: true}
	p, err := uiPrepare(uiRollback, in, uiLoginState{}, review)
	if err != nil || p.bundledOperation != "rollback" || p.cmd.pkg != "" || !strings.Contains(p.question, review.TermsSHA256) || strings.Contains(p.question, in.path) {
		t.Fatalf("bad bundle plan: %+v err=%v", p, err)
	}
	called := false
	b := uiBackend{bundle: func(op string, consent bool) (command, error) {
		called = true
		if op != "rollback" || !consent {
			t.Fatalf("bad bundle request: %q %v", op, consent)
		}
		return command{operation: op}, nil
	}, base: func() (string, error) { return `C:\fake`, nil }, apply: func(_ string, c command) (string, error) {
		if c.operation != "rollback" || c.pkg != "" {
			t.Fatal("bundle plan passed an override")
		}
		return "", nil
	}}
	if _, err := uiExecute(b, p, false); err != nil || called {
		t.Fatalf("decline reached bundle backend: %v", err)
	}
	if _, err := uiExecute(b, p, true); err != nil || !called {
		t.Fatalf("confirmation did not apply bundled package: %v", err)
	}
	if got := uiDisplayTerms(review.Terms); got != "合成条款\r\nTest only.\r\nNot for release." {
		t.Fatalf("native display changed non-newline text: %q", got)
	}
}

func TestSetupUILoginIsSeparateAndFailClosed(t *testing.T) {
	if _, err := uiPrepare(uiEnableLogin, uiInput{}, uiLoginState{}, nil); err == nil {
		t.Fatal("unknown/unverified startup state permitted enable")
	}
	onPlan, err := uiPrepare(uiEnableLogin, uiInput{}, uiLoginState{known: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	offPlan, err := uiPrepare(uiDisableLogin, uiInput{}, uiLoginState{known: true, enabled: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	current, calls, readErr := false, 0, error(nil)
	b := uiBackend{
		base:   func() (string, error) { return `C:\fake`, nil },
		status: func(string) (bool, error) { return current, readErr },
		login:  func(_ string, on bool) error { calls++; current = on; return nil },
	}
	if _, err := uiExecute(b, onPlan, false); err != nil || calls != 0 {
		t.Fatalf("declining login changed setting: %v", err)
	}
	readErr = errors.New("foreign fixture")
	if _, err := uiExecute(b, onPlan, true); !errors.Is(err, readErr) || calls != 0 {
		t.Fatalf("bad status didn't block setting: %v", err)
	}
	readErr = nil
	if _, err := uiExecute(b, onPlan, true); err != nil || calls != 1 || !current {
		t.Fatalf("affirmative enable didn't change setting: %v", err)
	}
	if _, err := uiExecute(b, onPlan, true); err == nil || calls != 1 {
		t.Fatalf("stale action changed setting: %v", err)
	}
	if _, err := uiExecute(b, offPlan, true); err != nil || calls != 2 || current {
		t.Fatalf("affirmative disable didn't change setting: %v", err)
	}
}

// Opt-in for a Windows session that supports native HWND creation. Uses a
// hidden test-only parent and never invokes real profile or lifecycle APIs.
func TestSetupUIHiddenNativeControls(t *testing.T) {
	if os.Getenv("SETUP_BASE_TEST_NATIVE_CONTROLS") != "1" {
		t.Skip("set SETUP_BASE_TEST_NATIVE_CONTROLS=1 for hidden HWND smoke")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	a, err := uiLoadWin()
	if err != nil {
		t.Fatal(err)
	}
	class := uiWide("STATIC")
	parent, _, _ := a.create.Call(0, uintptr(unsafe.Pointer(class)), 0, uiWinStyle, 0, 0, 690, 532, 0, 0, a.module, 0)
	if parent == 0 {
		t.Fatal("cannot create hidden Windows fixture")
	}
	defer a.destroy.Call(parent)
	// Exercise real Win32 multiline round-trip beyond a single screen,
	// including non-ASCII code units. Contract permits at most 32 KiB.
	terms := strings.Repeat("Synthetic only; 蓝色文本。\n", 940)
	if len(terms) > maxBundleTerms {
		t.Fatal("bad synthetic terms size")
	}
	s := uiSetup{win: a, window: parent, review: &setupBundleReview{Version: "0.0.0-test", Terms: terms}}
	if !s.createControls() {
		t.Fatal("could not create actual bundled controls or terms did not round-trip")
	}
	if s.controls[uiIDPath] != 0 || s.controls[uiIDSize] != 0 || s.controls[uiIDHash] != 0 || s.checked(uiIDAccept) || s.checked(uiIDKeep) {
		t.Fatal("bundled setup exposed override or default consent")
	}
	if isSetupBundle {
		review, ok := getSetupBundleReview()
		if !ok || review.TermsVersion == "" || review.PayloadSize < 1 {
			t.Fatal("actual embedded terms or payload failed verification")
		}
		parent2, _, _ := a.create.Call(0, uintptr(unsafe.Pointer(class)), 0, uiWinStyle, 0, 0, 690, 532, 0, 0, a.module, 0)
		if parent2 == 0 {
			t.Fatal("cannot create second hidden Windows fixture")
		}
		defer a.destroy.Call(parent2)
		exact := uiSetup{win: a, window: parent2, review: &review}
		if !exact.createControls() || !a.matchesText(exact.controls[uiIDTerms], uiDisplayTerms(review.Terms)) || exact.checked(uiIDAccept) || exact.checked(uiIDKeep) {
			t.Fatal("actual embedded terms did not round-trip in unchecked native setup UI")
		}
	}
}

func TestSetupUIWin32ABI(t *testing.T) {
	if got := unsafe.Sizeof(uiWindowClass{}); got != 72 {
		t.Errorf("WNDCLASSW layout %d, want 72", got)
	}
	if got := unsafe.Sizeof(uiMessage{}); got != 48 {
		t.Errorf("MSG layout %d, want 48", got)
	}
}
