package desktopui

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

const (
	wmDestroy        = 0x0002
	wmSize           = 0x0005
	wmSetFocus       = 0x0007
	wmPaint          = 0x000f
	wmClose          = 0x0010
	wmErase          = 0x0014
	wmSettingChange  = 0x001a
	wmGetMinMaxInfo  = 0x0024
	wmNCSize         = 0x0083
	wmNCDestroy      = 0x0082
	wmNCHitTest      = 0x0084
	wmKeyDown        = 0x0100
	wmCommand        = 0x0111
	wmTimer          = 0x0113
	wmMouseWheel     = 0x020a
	wmExitSizeMove   = 0x0232
	wmDPIChanged     = 0x02e0
	wmPrintClient    = 0x0318
	wmSysColorChange = 0x0015
	wmDisplayChange  = 0x007e

	wsVisible      = 0x10000000
	wsChild        = 0x40000000
	wsClipChildren = 0x02000000
	wsClipSiblings = 0x04000000
	wsTabStop      = 0x00010000
	windowStyle    = 0x80ce0000 | wsClipChildren
)

type point struct{ x, y int32 }

type message struct {
	window         uintptr
	id             uint32
	wParam, lParam uintptr
	time           uint32
	where          point
	private        uint32
}

type windowClass struct {
	style                              uint32
	proc                               uintptr
	classExtra, windowExtra            int32
	instance, icon, cursor, background uintptr
	menu, name                         *uint16
}

type monitorInfo struct {
	size       uint32
	full, work rect
	flags      uint32
}

type limits struct {
	reserved, maxSize, maxPosition, minTrack, maxTrack point
}

type paintInfo struct {
	dc      uintptr
	erase   int32
	bounds  rect
	restore int32
	update  int32
	pad     [32]byte
}

type highContrast struct {
	size, flags uint32
	scheme      uintptr
}

var (
	winInit  sync.Once
	winErr   error
	winProcs = map[string]*syscall.Proc{}
	instance uintptr
	subclass uintptr
	targets  sync.Map // HWND → *window, for all active UI threads.
)

const (
	windowClassName = "AetherHub.DesktopUI.Pairing"
	bodyClassName   = "AetherHub.DesktopUI.PairingBody"
)

func loadWin32() error {
	winInit.Do(func() { winErr = initWin32() })
	return winErr
}

func initWin32() error {
	// kernel32.dll is a Windows Known DLL already mapped by Go.
	kernel := syscall.NewLazyDLL("kernel32.dll")
	load := kernel.NewProc("LoadLibraryExW")
	systemDirectory := kernel.NewProc("GetSystemDirectoryW")
	var path [260]uint16
	n, _, err := systemDirectory.Call(uintptr(unsafe.Pointer(&path[0])), uintptr(len(path)))
	if n == 0 || n >= uintptr(len(path)) {
		return fmt.Errorf("GetSystemDirectoryW: %w", err)
	}
	dir := syscall.UTF16ToString(path[:n])
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("Windows system directory is not absolute")
	}
	libraries := []struct{ name, exports string }{
		{"user32.dll", `RegisterClassW CreateWindowExW DestroyWindow DefWindowProcW ShowWindow UpdateWindow
			GetMessageW DispatchMessageW TranslateMessage PostQuitMessage SetThreadDpiAwarenessContext
			GetDpiForWindow GetWindowDpiAwarenessContext AreDpiAwarenessContextsEqual SetWindowPos
			GetWindowRect GetClientRect GetParent MonitorFromWindow MonitorFromPoint GetMonitorInfoW GetCursorPos WindowFromPoint
			SystemParametersInfoW GetSysColor GetSystemMetrics BeginPaint EndPaint InvalidateRect
			LoadCursorW EnableWindow IsWindowEnabled SetFocus GetFocus GetKeyState
			SetWindowTextW SendMessageW PostMessageW SetTimer KillTimer DrawTextW FillRect
			NotifyWinEvent GetWindowTextW IsWindowVisible IsIconic GetProcessWindowStation
			GetUserObjectInformationW OpenInputDesktop CloseDesktop`},
		{"gdi32.dll", `CreateCompatibleDC DeleteDC CreateDIBSection SelectObject DeleteObject
			CreateSolidBrush BitBlt SetBkMode SetTextColor CreateFontW GetTextFaceW
			GdiFlush`},
		{"gdiplus.dll", `GdiplusStartup GdiplusShutdown GdipCreateFromHDC GdipDeleteGraphics
			GdipSetSmoothingMode GdipSetPixelOffsetMode GdipCreateSolidFill GdipDeleteBrush
			GdipCreatePath GdipAddPathArcI GdipClosePathFigure GdipFillPath GdipDeletePath
			GdipFillEllipseI GdipCreatePen1 GdipDeletePen GdipSetPenStartCap
			GdipSetPenEndCap GdipSetPenLineJoin GdipDrawLinesI GdipFlush`},
		{"comctl32.dll", "SetWindowSubclass DefSubclassProc RemoveWindowSubclass"},
		{"ole32.dll", "CoTaskMemAlloc CoTaskMemFree"},
		{"oleaut32.dll", "SysAllocString"},
		{"uiautomationcore.dll", `UiaReturnRawElementProvider UiaHostProviderFromHwnd UiaDisconnectProvider
			UiaClientsAreListening UiaRaiseAutomationEvent`},
	}
	for _, library := range libraries {
		filename := wide(filepath.Join(dir, library.name))
		handle, _, err := load.Call(uintptr(unsafe.Pointer(filename)), 0, 0x800) // LOAD_LIBRARY_SEARCH_SYSTEM32
		if handle == 0 {
			return fmt.Errorf("load system %s: %w", library.name, err)
		}
		dll := syscall.DLL{Name: library.name, Handle: syscall.Handle(handle)}
		for _, name := range strings.Fields(library.exports) {
			proc, err := dll.FindProc(name)
			if err != nil {
				return err
			}
			winProcs[name] = proc
		}
	}
	instance, _, err = kernel.NewProc("GetModuleHandleW").Call(0)
	if instance == 0 {
		return fmt.Errorf("GetModuleHandleW: %w", err)
	}
	callback := syscall.NewCallback(windowProc)
	subclass = syscall.NewCallback(childWindowProc)
	initAccessibility()
	for _, name := range []string{windowClassName, bodyClassName} {
		wc := windowClass{proc: callback, instance: instance, name: wide(name), cursor: win("LoadCursorW", 0, 32512)}
		if win("RegisterClassW", uintptr(unsafe.Pointer(&wc))) == 0 {
			return fmt.Errorf("register Win32 class %s", name)
		}
	}
	return nil
}

//go:uintptrescapes
func win(name string, args ...uintptr) uintptr {
	value, _, _ := winProcs[name].Call(args...)
	return value
}

func wide(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

func createWindow(class, text string, style uintptr, r rect, parent, id uintptr) uintptr {
	return win("CreateWindowExW", 0, uintptr(unsafe.Pointer(wide(class))), uintptr(unsafe.Pointer(wide(text))),
		style, uintptr(r.left), uintptr(r.top), uintptr(r.width()), uintptr(r.height()), parent, id, instance, 0)
}

func setText(hwnd uintptr, value string) {
	win("SetWindowTextW", hwnd, uintptr(unsafe.Pointer(wide(value))))
}

func windowText(hwnd uintptr) string {
	var text [512]uint16
	win("GetWindowTextW", hwnd, uintptr(unsafe.Pointer(&text[0])), uintptr(len(text)))
	return syscall.UTF16ToString(text[:])
}

func monitorWork(hwnd uintptr) (rect, error) {
	var monitor uintptr
	if hwnd == 0 {
		var cursor point
		win("GetCursorPos", uintptr(unsafe.Pointer(&cursor)))
		monitor = win("MonitorFromPoint", uintptr(uint64(uint32(cursor.x))|uint64(uint32(cursor.y))<<32), 2)
	} else {
		monitor = win("MonitorFromWindow", hwnd, 2)
	}
	info := monitorInfo{size: uint32(unsafe.Sizeof(monitorInfo{}))}
	if win("GetMonitorInfoW", monitor, uintptr(unsafe.Pointer(&info))) == 0 {
		return rect{}, fmt.Errorf("GetMonitorInfoW")
	}
	return info.work, nil
}

func clampToWork(r, work rect) rect {
	width, height := min(r.width(), work.width()), min(r.height(), work.height())
	x := min(max(r.left, work.left), work.right-width)
	y := min(max(r.top, work.top), work.bottom-height)
	return box(x, y, width, height)
}

func move(hwnd uintptr, r rect) {
	win("SetWindowPos", hwnd, 0, uintptr(r.left), uintptr(r.top), uintptr(r.width()), uintptr(r.height()), 0x14)
}
