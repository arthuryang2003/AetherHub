//go:build aetherhub_maintained_windows && aetherhub_gpu_setup_gui

package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

const (
	gpuWMClose    = 0x0010
	gpuWMDestroy  = 0x0002
	gpuWMCommand  = 0x0111
	gpuWMTimer    = 0x0113
	gpuWMSetFont  = 0x0030
	gpuBMGetCheck = 0x00F0
	gpuBMSetCheck = 0x00F1

	gpuWindowStyle       = 0x02CA0000 // WS_CLIPCHILDREN | WS_CAPTION | WS_SYSMENU | WS_MINIMIZEBOX
	gpuChildVisible      = 0x50000000 // WS_CHILD | WS_VISIBLE
	gpuTabStop           = 0x00010000
	gpuReadOnlyMultiline = 0x00A00804 // WS_BORDER | WS_VSCROLL | ES_READONLY | ES_MULTILINE
	gpuAutoCheck         = 0x0003     // BS_AUTOCHECKBOX
	gpuTimer             = 1
	gpuConsentID         = 101
	gpuInstallID         = 102
	gpuCancelID          = 103
)

var errGPUWindow = errors.New("无法完整打开 Windows GPU 安装窗口。未开始的安装不会运行。")

type gpuWindowClass struct {
	style                              uint32
	proc                               uintptr
	classExtra, wndExtra               int32
	instance, icon, cursor, background uintptr
	menu, name                         *uint16
}

type gpuRect struct{ left, top, right, bottom int32 }

type gpuMessage struct {
	window         uintptr
	id             uint32
	wParam, lParam uintptr
	time           uint32
	x, y           int32
	private        uint32
}

type gpuWin struct {
	module, font                                                             uintptr
	register, unregister, create, destroy, defWindow, adjustRect             *syscall.Proc
	show, getMessage, translate, dispatch, isDialog, setFocus, postQuit      *syscall.Proc
	cursor, send, setText, getText, textLength, enable, setTimer, messageBox *syscall.Proc
}

func gpuWide(text string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(text)
	return p
}

func gpuLoadDLL(system, dll string, exports map[string]**syscall.Proc) error {
	load := k32.NewProc("LoadLibraryExW")
	if err := load.Find(); err != nil {
		return err
	}
	name := gpuWide(filepath.Join(system, dll))
	// Restrict both the top-level path and dependency search to System32.
	h, _, err := load.Call(uintptr(unsafe.Pointer(name)), 0, 0x800 /* LOAD_LIBRARY_SEARCH_SYSTEM32 */)
	if h == 0 {
		return err
	}
	// Retain the system modules for the GUI process lifetime.
	library := syscall.DLL{Name: dll, Handle: syscall.Handle(h)}
	for name, slot := range exports {
		p, err := library.FindProc(name)
		if err != nil {
			return err
		}
		*slot = p
	}
	return nil
}

func gpuLoadWin() (*gpuWin, error) {
	_, system, err := systemPaths()
	if err != nil {
		return nil, err
	}
	getModule := k32.NewProc("GetModuleHandleW")
	if err := getModule.Find(); err != nil {
		return nil, err
	}
	module, _, _ := getModule.Call(0)
	if module == 0 {
		return nil, errGPUWindow
	}
	a := &gpuWin{module: module}
	if err := gpuLoadDLL(system, "user32.dll", map[string]**syscall.Proc{
		"RegisterClassW": &a.register, "UnregisterClassW": &a.unregister, "CreateWindowExW": &a.create,
		"DestroyWindow": &a.destroy, "DefWindowProcW": &a.defWindow, "ShowWindow": &a.show,
		"AdjustWindowRectEx": &a.adjustRect, "GetMessageW": &a.getMessage, "TranslateMessage": &a.translate,
		"DispatchMessageW": &a.dispatch, "IsDialogMessageW": &a.isDialog, "PostQuitMessage": &a.postQuit,
		"SetFocus": &a.setFocus, "LoadCursorW": &a.cursor, "SendMessageW": &a.send,
		"SetWindowTextW": &a.setText, "GetWindowTextW": &a.getText, "GetWindowTextLengthW": &a.textLength,
		"EnableWindow": &a.enable, "SetTimer": &a.setTimer, "MessageBoxW": &a.messageBox,
	}); err != nil {
		return nil, err
	}
	var stock *syscall.Proc
	if err := gpuLoadDLL(system, "gdi32.dll", map[string]**syscall.Proc{"GetStockObject": &stock}); err != nil {
		return nil, err
	}
	a.font, _, _ = stock.Call(17) // DEFAULT_GUI_FONT
	if a.font == 0 {
		return nil, errGPUWindow
	}
	return a, nil
}

func (a *gpuWin) child(owner, id uintptr, class, text string, styles uintptr, x, y, width, height uintptr) uintptr {
	typ, label := gpuWide(class), gpuWide(text)
	if typ == nil || label == nil {
		return 0
	}
	h, _, _ := a.create.Call(0, uintptr(unsafe.Pointer(typ)), uintptr(unsafe.Pointer(label)), gpuChildVisible|styles,
		x, y, width, height, owner, id, a.module, 0)
	if h != 0 {
		a.send.Call(h, gpuWMSetFont, a.font, 1)
	}
	return h
}

func (a *gpuWin) matchesText(window uintptr, expected string) bool {
	size := len(utf16.Encode([]rune(expected)))
	n, _, _ := a.textLength.Call(window)
	if n != uintptr(size) {
		return false
	}
	buf := make([]uint16, size+1)
	got, _, _ := a.getText.Call(window, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return got == n && syscall.UTF16ToString(buf[:got]) == expected
}

func (a *gpuWin) showText(window uintptr, text string) {
	p := gpuWide(strings.ReplaceAll(text, "\x00", "�"))
	a.setText.Call(window, uintptr(unsafe.Pointer(p)))
}

func (a *gpuWin) showError(err error) {
	a.showErrorWithTitle(err, gpuSetupTitle)
}

func (a *gpuWin) showErrorWithTitle(err error, caption string) {
	p, title := gpuWide(err.Error()), gpuWide(caption)
	a.messageBox.Call(0, uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(title)), 0x10) // MB_ICONERROR
}

type gpuSetup struct {
	win                                            *gpuWin
	apply                                          func(options, io.Writer) error
	window, review, consent, start, cancel, status uintptr
	notice                                         string
	quitOnDestroy, tried, busy                     bool
	progress                                       chan string
	result                                         chan error
	worker                                         sync.WaitGroup
}

func (s *gpuSetup) createControls() bool {
	a, h := s.win, s.window
	intro := a.child(h, 0, "STATIC", gpuSetupIntroduction, 0, 16, 12, 648, 45)
	s.review = a.child(h, 0, "EDIT", s.notice, gpuReadOnlyMultiline|gpuTabStop, 16, 60, 648, 270)
	s.consent = a.child(h, gpuConsentID, "BUTTON", "我已阅读清单，允许本次从列出的官方地址下载并安装上述固定文件。", gpuAutoCheck|gpuTabStop, 16, 338, 648, 25)
	s.status = a.child(h, 0, "EDIT", gpuSetupReady, gpuReadOnlyMultiline|gpuTabStop, 16, 371, 648, 74)
	s.start = a.child(h, gpuInstallID, "BUTTON", "下载并安装", gpuTabStop, 426, 454, 116, 30)
	s.cancel = a.child(h, gpuCancelID, "BUTTON", "取消", gpuTabStop, 548, 454, 116, 30)
	if intro == 0 || s.review == 0 || s.consent == 0 || s.status == 0 || s.start == 0 || s.cancel == 0 {
		return false
	}
	a.send.Call(s.consent, gpuBMSetCheck, 0, 0)
	a.enable.Call(s.start, 0)
	return a.matchesText(s.review, s.notice)
}

func (s *gpuSetup) canStart() bool {
	if s.window == 0 || s.start == 0 || s.apply == nil || s.tried || s.busy {
		return false
	}
	checked, _, _ := s.win.send.Call(s.consent, gpuBMGetCheck, 0, 0)
	return checked == 1 && s.win.matchesText(s.review, s.notice)
}

func (s *gpuSetup) close() {
	if !s.busy {
		s.win.destroy.Call(s.window)
	}
}

func (s *gpuSetup) begin() {
	if !s.canStart() {
		return
	}
	s.tried, s.busy = true, true
	a := s.win
	a.send.Call(s.consent, gpuBMSetCheck, 0, 0)
	for _, window := range []uintptr{s.start, s.cancel, s.consent} {
		a.enable.Call(window, 0)
	}
	a.showText(s.status, "正在准备已固定的本地媒体。请保持窗口打开；安装开始后将运行到完成或失败。")
	s.worker.Add(1)
	go func() {
		defer s.worker.Done()
		s.result <- s.apply(options{download: true, accept: true}, gpuSetupProgress{s.progress})
	}()
}

// Forward only the pinned-asset progress lines, not the existing CLI-only
// success instruction. Never block the installer on painting the window.
type gpuSetupProgress struct{ progress chan<- string }

func (p gpuSetupProgress) Write(buf []byte) (int, error) {
	if name, ok := strings.CutPrefix(strings.TrimSpace(string(buf)), "Verifying "); ok {
		select {
		case p.progress <- "正在获取并校验 " + name + "。请保持窗口打开。":
		default:
		}
	}
	return len(buf), nil
}

func (s *gpuSetup) refresh() {
	if !s.busy {
		return
	}
	select {
	case p := <-s.progress:
		s.win.showText(s.status, p)
	default:
	}
	select {
	case err := <-s.result:
		s.busy = false
		if err == nil {
			s.win.showText(s.status, gpuSetupSuccess)
		} else {
			s.win.showText(s.status, "安装未报告成功。安装程序不会覆盖现有 local-media。\r\n"+err.Error())
		}
		s.win.showText(s.cancel, "关闭")
		s.win.enable.Call(s.cancel, 1)
	default:
	}
}

func (s *gpuSetup) windowProc(h, msg, wParam, lParam uintptr) uintptr {
	switch msg {
	case gpuWMCommand:
		if s.window != h || lParam == 0 || uint16(wParam>>16) != 0 { // BN_CLICKED from one of our controls
			break
		}
		switch {
		case uint16(wParam) == gpuConsentID && lParam == s.consent:
			var enabled uintptr
			if s.canStart() {
				enabled = 1
			}
			s.win.enable.Call(s.start, enabled)
		case uint16(wParam) == gpuInstallID && lParam == s.start:
			s.begin()
		case uint16(wParam) == gpuCancelID && lParam == s.cancel:
			s.close()
		}
		return 0
	case gpuWMClose:
		s.close()
		return 0
	case gpuWMDestroy:
		s.window = 0
		if s.quitOnDestroy {
			s.win.postQuit.Call(0)
		}
		return 0
	case gpuWMTimer:
		if wParam == gpuTimer {
			s.refresh()
			return 0
		}
	}
	r, _, _ := s.win.defWindow.Call(h, msg, wParam, lParam)
	return r
}

// open creates the fully populated window hidden; callers decide whether to
// show it. Tests use the same controls with an injected installer callback.
func (s *gpuSetup) open() (func(), error) {
	a := s.win
	name, title := gpuWide("AetherHubInternalGPUSetupV1"), gpuWide(gpuSetupTitle)
	cursor, _, _ := a.cursor.Call(0, 32512) // IDC_ARROW
	if cursor == 0 {
		return nil, errGPUWindow
	}
	class := gpuWindowClass{proc: syscall.NewCallback(s.windowProc), instance: a.module, cursor: cursor, background: 16, name: name}
	atom, _, _ := a.register.Call(uintptr(unsafe.Pointer(&class)))
	runtime.KeepAlive(name)
	if atom == 0 {
		return nil, errGPUWindow
	}
	cleanup := func() {
		// In case of message-pump failure still let install finish its own cleanup.
		s.worker.Wait()
		if s.window != 0 {
			a.destroy.Call(s.window)
		}
		a.unregister.Call(uintptr(unsafe.Pointer(name)), a.module)
	}
	const controlParent = 0x10000 // WS_EX_CONTROLPARENT
	area := gpuRect{right: 680, bottom: 500}
	ok, _, _ := a.adjustRect.Call(uintptr(unsafe.Pointer(&area)), gpuWindowStyle, 0, controlParent)
	if ok == 0 {
		cleanup()
		return nil, errGPUWindow
	}
	s.window, _, _ = a.create.Call(controlParent, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(title)), gpuWindowStyle,
		0x80000000, 0x80000000, uintptr(area.right-area.left), uintptr(area.bottom-area.top), 0, 0, a.module, 0)
	if s.window == 0 || !s.createControls() {
		cleanup()
		return nil, errGPUWindow
	}
	return cleanup, nil
}

func newGPUSetup(a *gpuWin, apply func(options, io.Writer) error) *gpuSetup {
	return &gpuSetup{win: a, apply: apply, notice: gpuSetupNotice(), progress: make(chan string, 8), result: make(chan error, 1)}
}

func gpuSetupApply(opts options, log io.Writer) error {
	if err := gpuSetupRequireStandardToken(); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return install(filepath.Dir(exe), opts, log)
}

func runGPUSetup(a *gpuWin) error {
	s := newGPUSetup(a, gpuSetupApply)
	cleanup, err := s.open()
	if err != nil {
		return err
	}
	defer cleanup()
	if timer, _, _ := a.setTimer.Call(s.window, gpuTimer, 100, 0); timer == 0 {
		return errGPUWindow
	}
	s.quitOnDestroy = true
	a.show.Call(s.window, 1) // SW_SHOWNORMAL
	a.setFocus.Call(s.review)
	for {
		var m gpuMessage
		r, _, _ := a.getMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		switch int32(r) {
		case -1:
			return errGPUWindow
		case 0:
			return nil
		}
		if s.window == 0 {
			continue
		}
		if handled, _, _ := a.isDialog.Call(s.window, uintptr(unsafe.Pointer(&m))); handled == 0 {
			a.translate.Call(uintptr(unsafe.Pointer(&m)))
			a.dispatch.Call(uintptr(unsafe.Pointer(&m)))
		}
	}
}

func legacyGPUSetupEntry() {
	// This tagged build never dispatches command-line options or falls back to
	// the CLI, including after a native window initialization error.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	a, err := gpuLoadWin()
	if err != nil {
		os.Exit(1)
	}
	if err := runGPUSetup(a); err != nil {
		a.showError(err)
		os.Exit(1)
	}
}
