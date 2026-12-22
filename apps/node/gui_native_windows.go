//go:build windows && aetherhub_node_gui

package main

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"
)

const (
	guiWMClose   = 0x0010
	guiWMDestroy = 0x0002
	guiWMCommand = 0x0111
	guiWMTimer   = 0x0113
	guiWMSetFont = 0x0030

	guiWSChild   = 0x40000000
	guiWSVisible = 0x10000000
	guiWSTabStop = 0x00010000
	guiWSBorder  = 0x00800000
	guiWinStyle  = 0x02CA0000 // WS_CLIPCHILDREN | WS_CAPTION | WS_SYSMENU | WS_MINIMIZEBOX
	guiCWDefault = 0x80000000
	guiTimer     = 1
)

var errGUINative = errors.New("native Node window unavailable")

type guiWindowClass struct {
	style                              uint32
	proc                               uintptr
	classExtra, wndExtra               int32
	instance, icon, cursor, background uintptr
	menu, name                         *uint16
}

type guiMessage struct {
	window         uintptr
	id             uint32
	wParam, lParam uintptr
	time           uint32
	x, y           int32
}

type guiWinAPI struct {
	module, font                                                                             uintptr
	dir                                                                                      string
	registerClass, unregisterClass, createWindow, destroyWindow, defWindowProc               *syscall.Proc
	showWindow, updateWindow, getMessage, isDialogMessage, translateMessage, dispatchMessage *syscall.Proc
	postQuitMessage, loadCursor, sendMessage, setWindowText, getWindowText                   *syscall.Proc
	enableWindow, setFocus, setTimer, killTimer, messageBox, shellExecute                    *syscall.Proc
}

func guiWide(s string) *uint16 {
	// All uses are fixed labels, numeric measurement text, or the validated
	// ASCII approval code. No network response is passed directly to Win32.
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

func guiBindSystem(api *guiWinAPI, load *syscall.LazyProc, name string, slots map[string]**syscall.Proc) error {
	// Exact OS path plus LOAD_LIBRARY_SEARCH_SYSTEM32: DLL dependencies do
	// not search the portable program directory, PATH, or its working dir.
	const searchSystem32 = 0x00000800
	path := guiWide(filepath.Join(api.dir, name))
	h, _, _ := load.Call(uintptr(unsafe.Pointer(path)), 0, searchSystem32)
	if h == 0 {
		return errGUINative
	}
	library := syscall.DLL{Name: name, Handle: syscall.Handle(h)}
	for symbol, slot := range slots {
		p, err := library.FindProc(symbol)
		if err != nil {
			return errGUINative
		}
		*slot = p
	}
	// Kept open for the process lifetime, as are the Go syscall stubs.
	return nil
}

func guiLoadNative() (*guiWinAPI, error) {
	// Existing kernel32 is a Windows Known DLL and is already mapped by Go.
	load := kernel32.NewProc("LoadLibraryExW")
	module := kernel32.NewProc("GetModuleHandleW")
	for _, p := range []*syscall.LazyProc{load, module, systemDir} {
		if p.Find() != nil {
			return nil, errGUINative
		}
	}
	buf := make([]uint16, 32768)
	n, _, _ := systemDir.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 || n >= uintptr(len(buf)) {
		return nil, errGUINative
	}
	dir := syscall.UTF16ToString(buf[:n])
	if !filepath.IsAbs(dir) {
		return nil, errGUINative
	}
	h, _, _ := module.Call(0)
	if h == 0 {
		return nil, errGUINative
	}
	a := &guiWinAPI{module: h, dir: dir}
	if err := guiBindSystem(a, load, "user32.dll", map[string]**syscall.Proc{
		"RegisterClassW": &a.registerClass, "UnregisterClassW": &a.unregisterClass,
		"CreateWindowExW": &a.createWindow, "DestroyWindow": &a.destroyWindow, "DefWindowProcW": &a.defWindowProc,
		"ShowWindow": &a.showWindow, "UpdateWindow": &a.updateWindow, "GetMessageW": &a.getMessage,
		"IsDialogMessageW": &a.isDialogMessage, "TranslateMessage": &a.translateMessage, "DispatchMessageW": &a.dispatchMessage,
		"PostQuitMessage": &a.postQuitMessage, "LoadCursorW": &a.loadCursor, "SendMessageW": &a.sendMessage,
		"SetWindowTextW": &a.setWindowText, "GetWindowTextW": &a.getWindowText,
		"EnableWindow": &a.enableWindow, "SetFocus": &a.setFocus, "SetTimer": &a.setTimer, "KillTimer": &a.killTimer,
		"MessageBoxW": &a.messageBox,
	}); err != nil {
		return nil, err
	}
	var getStockObject *syscall.Proc
	if err := guiBindSystem(a, load, "gdi32.dll", map[string]**syscall.Proc{"GetStockObject": &getStockObject}); err != nil {
		return nil, err
	}
	a.font, _, _ = getStockObject.Call(17) // DEFAULT_GUI_FONT
	return a, nil
}

func (a *guiWinAPI) openApproval(owner uintptr) bool {
	if !guiAllowedApprovalURL(verificationURI) {
		return false
	}
	if a.shellExecute == nil {
		if err := guiBindSystem(a, kernel32.NewProc("LoadLibraryExW"), "shell32.dll", map[string]**syscall.Proc{"ShellExecuteW": &a.shellExecute}); err != nil {
			return false
		}
	}
	verb, url, dir := guiWide("open"), guiWide(guiApprovalURL), guiWide(a.dir)
	// No arguments, caller-controlled path, shell command line, or device
	// code. Only the OS default browser receives the one reviewed HTTPS URL.
	r, _, _ := a.shellExecute.Call(owner, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(url)), 0, uintptr(unsafe.Pointer(dir)), 1)
	return r > 32
}

func (a *guiWinAPI) setText(window uintptr, value string) {
	p := guiWide(value)
	if p != nil {
		a.setWindowText.Call(window, uintptr(unsafe.Pointer(p)))
	}
}

func (a *guiWinAPI) text(window uintptr) string {
	var buf [81]uint16
	a.getWindowText.Call(window, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return syscall.UTF16ToString(buf[:])
}

func (a *guiWinAPI) child(owner uintptr, id uint16, class, caption string, style uintptr, x, y, w, h int) uintptr {
	typ, label := guiWide(class), guiWide(caption)
	child, _, _ := a.createWindow.Call(0, uintptr(unsafe.Pointer(typ)), uintptr(unsafe.Pointer(label)), guiWSChild|guiWSVisible|style,
		uintptr(x), uintptr(y), uintptr(w), uintptr(h), owner, uintptr(id), a.module, 0)
	if child != 0 && a.font != 0 {
		a.sendMessage.Call(child, guiWMSetFont, a.font, 1)
	}
	return child
}

func init() {
	guiRunner = runGUI
	guiStartupUnavailable = guiShowStartupUnavailable
}

func guiShowStartupUnavailable() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	api, err := guiLoadNative()
	if err != nil {
		return
	}
	message := guiWide("无法打开 AetherHub Node。请先关闭其他节点窗口，或等待安装/更新完成。若问题仍在，请检查本机用户配置是否可用。")
	title := guiWide("AetherHub Node")
	api.messageBox.Call(0, uintptr(unsafe.Pointer(message)), uintptr(unsafe.Pointer(title)), 0x30) // MB_OK | MB_ICONWARNING
}

func runGUI(ctx context.Context) error {
	if runtime.GOARCH != "amd64" {
		return errGUINative
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	a, err := guiLoadNative()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s := newGUIState(ctx, a)
	defer close(s.done)
	className := guiWide("AetherHubNodeForegroundWindowV1")
	caption := guiWide(guiWindowCaption)
	cursor, _, _ := a.loadCursor.Call(0, 32512)                                                                                        // IDC_ARROW
	wc := guiWindowClass{proc: syscall.NewCallback(s.windowProc), instance: a.module, cursor: cursor, background: 16, name: className} // COLOR_BTNFACE + 1
	class, _, _ := a.registerClass.Call(uintptr(unsafe.Pointer(&wc)))
	if class == 0 {
		return errGUINative
	}
	defer func() { a.unregisterClass.Call(uintptr(unsafe.Pointer(className)), a.module) }()
	s.window, _, _ = a.createWindow.Call(0, uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(caption)), guiWinStyle,
		guiCWDefault, guiCWDefault, 710, 630, 0, 0, a.module, 0)
	if s.window == 0 {
		return errGUINative
	}
	defer func() {
		if s.window != 0 {
			s.destroy()
		}
	}()
	if !s.createControls() {
		return errGUINative
	}
	timer, _, _ := a.setTimer.Call(s.window, guiTimer, 100, 0)
	if timer == 0 {
		return errGUINative
	}
	s.refreshPaired()
	s.render()
	a.showWindow.Call(s.window, 1)
	a.updateWindow.Call(s.window)
	for {
		var message guiMessage
		r, _, _ := a.getMessage.Call(uintptr(unsafe.Pointer(&message)), 0, 0, 0)
		switch int32(r) {
		case -1:
			return errGUINative
		case 0:
			if s.window != 0 {
				return errGUINative
			}
			return nil
		}
		if handled, _, _ := a.isDialogMessage.Call(s.window, uintptr(unsafe.Pointer(&message))); handled == 0 {
			a.translateMessage.Call(uintptr(unsafe.Pointer(&message)))
			a.dispatchMessage.Call(uintptr(unsafe.Pointer(&message)))
		}
	}
}
