//go:build windows && amd64 && aetherhub_setup_gui

package main

import (
	"errors"
	"path/filepath"
	"runtime"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

const (
	uiWMClose   = 0x0010
	uiWMDestroy = 0x0002
	uiWMCommand = 0x0111
	uiWMTimer   = 0x0113
	uiWMSetFont = 0x0030

	uiWSChild   = 0x40000000
	uiWSVisible = 0x10000000
	uiWSTabStop = 0x00010000
	uiWSBorder  = 0x00800000
	uiWSVScroll = 0x00200000
	uiWinStyle  = 0x02CA0000 // WS_CLIPCHILDREN | WS_CAPTION | WS_SYSMENU | WS_MINIMIZEBOX
	uiCWDefault = 0x80000000
	uiTimer     = 1

	uiEMLimitText   = 0x00C5
	uiBMGetCheck    = 0x00F0
	uiBMSetCheck    = 0x00F1
	uiENChange      = 0x0300
	uiESAutoHScroll = 0x0080
	uiESReadOnly    = 0x0800
	uiESMultiLine   = 0x0004
	uiBSAutoCheck   = 0x0003
	uiBSMultiline   = 0x2000
)

var errSetupWindow = errors.New("cannot open the native Windows setup window")

type uiWindowClass struct {
	style                              uint32
	proc                               uintptr
	classExtra, wndExtra               int32
	instance, icon, cursor, background uintptr
	menu, name                         *uint16
}

type uiMessage struct {
	window         uintptr
	id             uint32
	wParam, lParam uintptr
	time           uint32
	x, y           int32
	private        uint32
}

type uiWin struct {
	module, font                                                 uintptr
	register, unregister, create, destroy, defWindow             *syscall.Proc
	show, getMessage, translate, dispatch, isDialog              *syscall.Proc
	postQuit, cursor, send, setText, getText, textLength, enable *syscall.Proc
	setTimer, killTimer, messageBox                              *syscall.Proc
}

func uiWide(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

func uiSystemDLL(load *syscall.LazyProc, dir, dll string, exports map[string]**syscall.Proc) error {
	// Restrict the top-level DLL and its dependency search to System32.
	p := uiWide(filepath.Join(dir, dll))
	h, _, _ := load.Call(uintptr(unsafe.Pointer(p)), 0, 0x00000800) // LOAD_LIBRARY_SEARCH_SYSTEM32
	if h == 0 {
		return errSetupWindow
	}
	// The GUI runs once; the OS unloads these handles at process exit.
	library := syscall.DLL{Name: dll, Handle: syscall.Handle(h)}
	for name, slot := range exports {
		proc, err := library.FindProc(name)
		if err != nil {
			return errSetupWindow
		}
		*slot = proc
	}
	return nil
}

func uiLoadWin() (*uiWin, error) {
	// The existing kernel is an OS KnownDLL already loaded by the runtime.
	load := kernel.NewProc("LoadLibraryExW")
	getDir := kernel.NewProc("GetSystemDirectoryW")
	getModule := kernel.NewProc("GetModuleHandleW")
	if load.Find() != nil || getDir.Find() != nil || getModule.Find() != nil {
		return nil, errSetupWindow
	}
	var buffer [32768]uint16
	n, _, _ := getDir.Call(uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)))
	if n == 0 || n >= uintptr(len(buffer)) {
		return nil, errSetupWindow
	}
	dir := syscall.UTF16ToString(buffer[:n])
	if _, _, err := localPath(dir); err != nil {
		return nil, errSetupWindow
	}
	module, _, _ := getModule.Call(0)
	if module == 0 {
		return nil, errSetupWindow
	}
	a := &uiWin{module: module}
	if err := uiSystemDLL(load, dir, "user32.dll", map[string]**syscall.Proc{
		"RegisterClassW": &a.register, "UnregisterClassW": &a.unregister, "CreateWindowExW": &a.create,
		"DestroyWindow": &a.destroy, "DefWindowProcW": &a.defWindow, "ShowWindow": &a.show,
		"GetMessageW": &a.getMessage, "TranslateMessage": &a.translate, "DispatchMessageW": &a.dispatch,
		"IsDialogMessageW": &a.isDialog, "PostQuitMessage": &a.postQuit, "LoadCursorW": &a.cursor,
		"SendMessageW": &a.send, "SetWindowTextW": &a.setText, "GetWindowTextW": &a.getText,
		"GetWindowTextLengthW": &a.textLength, "EnableWindow": &a.enable, "SetTimer": &a.setTimer, "KillTimer": &a.killTimer,
		"MessageBoxW": &a.messageBox,
	}); err != nil {
		return nil, err
	}
	var stock *syscall.Proc
	if err := uiSystemDLL(load, dir, "gdi32.dll", map[string]**syscall.Proc{"GetStockObject": &stock}); err != nil {
		return nil, err
	}
	a.font, _, _ = stock.Call(17) // DEFAULT_GUI_FONT
	if a.font == 0 {
		return nil, errSetupWindow
	}
	return a, nil
}

func (a *uiWin) child(owner uintptr, id uint16, class, text string, styles uintptr, x, y, w, h int) uintptr {
	typ, label := uiWide(class), uiWide(text)
	child, _, _ := a.create.Call(0, uintptr(unsafe.Pointer(typ)), uintptr(unsafe.Pointer(label)), uiWSChild|uiWSVisible|styles,
		uintptr(x), uintptr(y), uintptr(w), uintptr(h), owner, uintptr(id), a.module, 0)
	if child != 0 {
		a.send.Call(child, uiWMSetFont, a.font, 1)
	}
	return child
}

func (a *uiWin) text(h uintptr, max int) string {
	var buf [uiPathLimit + 1]uint16
	n, _, _ := a.getText.Call(h, uintptr(unsafe.Pointer(&buf[0])), uintptr(max+1))
	if n > uintptr(max) {
		return ""
	}
	return syscall.UTF16ToString(buf[:n])
}

func (a *uiWin) showText(h uintptr, text string) {
	p := uiWide(text)
	if p != nil {
		a.setText.Call(h, uintptr(unsafe.Pointer(p)))
	}
}

func (a *uiWin) matchesText(h uintptr, text string) bool {
	n, _, _ := a.textLength.Call(h)
	if n != uintptr(len(utf16.Encode([]rune(text)))) {
		return false
	}
	buf := make([]uint16, int(n)+1)
	got, _, _ := a.getText.Call(h, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return got == n && syscall.UTF16ToString(buf[:got]) == text
}

func (a *uiWin) showBundleError() {
	label := uiWide("此离线基础版安装包无法通过校验，或无法完整显示内嵌条款。安装未进行。")
	title := uiWide("AetherHub Node 基础版安装")
	a.messageBox.Call(0, uintptr(unsafe.Pointer(label)), uintptr(unsafe.Pointer(title)), 0x10) // MB_OK | MB_ICONERROR
}

func (a *uiWin) confirm(h uintptr, p uiPlan) bool {
	title, message := uiWide(p.title), uiWide(p.question)
	if title == nil || message == nil {
		return false
	}
	r, _, _ := a.messageBox.Call(h, uintptr(unsafe.Pointer(message)), uintptr(unsafe.Pointer(title)), 0x0001|0x0020|0x0100) // MB_OKCANCEL | MB_ICONQUESTION | MB_DEFBUTTON2
	return r == 1                                                                                                           // IDOK; zero, Escape or any other result never authorize a change.
}

func init() { setupGUI = runSetupGUI }

func runSetupGUI() error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	a, err := uiLoadWin()
	if err != nil {
		return err
	}
	s := &uiSetup{win: a, results: make(chan uiResult, 1), backend: uiBackend{
		base: perUserBase, apply: apply, status: loginLaunchStatus, login: setLoginLaunch, bundle: makeBundledCommand,
	}}
	if isSetupBundle {
		review, ok := getSetupBundleReview()
		if !ok {
			a.showBundleError()
			return errBundleUnavailable
		}
		s.review = &review
	}
	name, title := uiWide("AetherHubNodeBaseSetupWindowV1"), uiWide("AetherHub Node · Windows 基础版安装")
	cursor, _, _ := a.cursor.Call(0, 32512) // IDC_ARROW
	if cursor == 0 {
		return errSetupWindow
	}
	wc := uiWindowClass{proc: syscall.NewCallback(s.windowProc), instance: a.module, cursor: cursor, background: 16, name: name}
	registered, _, _ := a.register.Call(uintptr(unsafe.Pointer(&wc)))
	runtime.KeepAlive(name)
	if registered == 0 {
		return errSetupWindow
	}
	defer func() { a.unregister.Call(uintptr(unsafe.Pointer(name)), a.module) }()
	s.window, _, _ = a.create.Call(0, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(title)), uiWinStyle,
		uiCWDefault, uiCWDefault, 690, 532, 0, 0, a.module, 0)
	if s.window == 0 {
		return errSetupWindow
	}
	defer func() {
		if s.window != 0 {
			a.destroy.Call(s.window)
		}
	}()
	if !s.createControls() {
		if s.review != nil {
			a.showBundleError()
		}
		return errSetupWindow
	}
	if r, _, _ := a.setTimer.Call(s.window, uiTimer, 100, 0); r == 0 {
		return errSetupWindow
	}
	s.startProbe()
	a.show.Call(s.window, 1) // SW_SHOWNORMAL
	for {
		var m uiMessage
		r, _, _ := a.getMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		switch int32(r) {
		case -1:
			return errSetupWindow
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
