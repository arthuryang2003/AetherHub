//go:build windows && aetherhub_node_gui

package main

import (
	"syscall"
	"time"
	"unsafe"
)

const (
	guiTrayMessage  = 0x8001 // WM_APP + 1
	guiTrayIconID   = 1
	guiTrayAdd      = 0
	guiTrayModify   = 1
	guiTrayDelete   = 2
	guiTraySetFocus = 3
	guiTrayVersion  = 4 // NIM_SETVERSION and NOTIFYICON_VERSION_4

	guiTrayReopen = 1
	guiTrayExit   = 2

	guiTrayPrimaryMouse = 0x0202 // WM_LBUTTONUP (also accepted from version 4 shells)
	guiTraySelect       = 0x0400 // NIN_SELECT
	guiTrayKeySelect    = 0x0401 // NIN_KEYSELECT
	guiTrayContextMenu  = 0x007B // WM_CONTEXTMENU
)

// NOTIFYICONDATAW from shellapi.h. This GUI only runs on Windows amd64.
// The unused fields remain zero; no balloon, GUID, or variable text is sent.
type guiNotifyIcon struct {
	size                uint32
	window              uintptr
	id, flags, callback uint32
	icon                uintptr
	tip                 [128]uint16
	state, stateMask    uint32
	info                [256]uint16
	version             uint32
	infoTitle           [64]uint16
	infoFlags           uint32
	guid                [16]byte
	balloonIcon         uintptr
}

type guiTrayIdentifier struct {
	size   uint32
	window uintptr
	id     uint32
	guid   [16]byte
}

type guiTrayAPI struct {
	notify, getRect, isVisible, isIconic, setForeground, postMessage, getCursorPos *syscall.Proc
	createMenu, appendMenu, trackMenu, destroyMenu                                 *syscall.Proc
	icon, taskbarCreated                                                           uintptr
}

func (a *guiWinAPI) loadTray() *guiTrayAPI {
	t := new(guiTrayAPI)
	var loadIcon, registerMessage *syscall.Proc
	load := kernel32.NewProc("LoadLibraryExW")
	if guiBindSystem(a, load, "user32.dll", map[string]**syscall.Proc{
		"LoadIconW": &loadIcon, "RegisterWindowMessageW": &registerMessage,
		"IsWindowVisible": &t.isVisible, "IsIconic": &t.isIconic,
		"SetForegroundWindow": &t.setForeground, "PostMessageW": &t.postMessage,
		"GetCursorPos":    &t.getCursorPos,
		"CreatePopupMenu": &t.createMenu, "AppendMenuW": &t.appendMenu,
		"TrackPopupMenu": &t.trackMenu, "DestroyMenu": &t.destroyMenu,
	}) != nil || guiBindSystem(a, load, "shell32.dll", map[string]**syscall.Proc{
		"Shell_NotifyIconW": &t.notify, "Shell_NotifyIconGetRect": &t.getRect,
	}) != nil {
		return nil
	}
	t.icon, _, _ = loadIcon.Call(0, 32512) // shared OS IDI_APPLICATION; don't destroy
	t.taskbarCreated, _, _ = registerMessage.Call(uintptr(unsafe.Pointer(guiWide("TaskbarCreated"))))
	if t.icon == 0 || t.taskbarCreated == 0 {
		return nil
	}
	return t
}

func (a *guiTrayAPI) send(window uintptr, op uint32) bool {
	d := guiNotifyIcon{window: window, id: guiTrayIconID}
	d.size = uint32(unsafe.Sizeof(d))
	switch op {
	case guiTrayAdd, guiTrayModify:
		const nifMessage, nifIcon, nifTip, nifShowTip = 1, 2, 4, 0x80
		d.flags, d.callback = nifMessage|nifTip|nifShowTip, guiTrayMessage
		copy(d.tip[:], syscall.StringToUTF16("AetherHub Node · 空闲（未运行任务）"))
		if op == guiTrayAdd {
			d.flags |= nifIcon
			d.icon = a.icon
		}
	case guiTrayVersion:
		d.version = guiTrayVersion
	}
	r, _, _ := a.notify.Call(uintptr(op), uintptr(unsafe.Pointer(&d)))
	return r != 0
}

// All access is on the GUI thread. Failed deletion leaves a pending cleanup
// attempt for the next opt-in or exit. The identity is always the same HWND/ID.
type guiTrayState struct {
	hidden, registered bool
}

func (t *guiTrayState) enter(notify func(uint32) bool, hide func() bool) bool {
	if t.hidden {
		return false
	}
	t.remove(notify)
	if !notify(guiTrayAdd) {
		return false
	}
	t.registered = true
	if !notify(guiTrayVersion) || !hide() {
		t.remove(notify)
		return false
	}
	t.hidden = true
	return true
}

func (t *guiTrayState) restore(notify func(uint32) bool, show func() bool) bool {
	if !t.hidden {
		return true
	}
	if !show() {
		return false
	}
	t.hidden = false
	t.remove(notify)
	return true
}

func (t *guiTrayState) remove(notify func(uint32) bool) {
	if t.registered && notify(guiTrayDelete) {
		t.registered = false
	}
}

func (s *guiState) notifyTray(op uint32) bool {
	return s.trayAPI != nil && s.window != 0 && s.trayAPI.send(s.window, op)
}

func (s *guiState) enterTray() {
	if !s.canEnterTray() {
		return
	}
	if !s.trayAttempted {
		s.trayAttempted = true
		s.trayAPI = s.api.loadTray()
	}
	if s.trayAPI != nil && s.tray.enter(s.notifyTray, func() bool {
		// ShowWindow returns the previous visibility, not success.
		s.api.showWindow.Call(s.window, 0) // SW_HIDE
		visible, _, _ := s.trayAPI.isVisible.Call(s.window)
		return visible == 0
	}) {
		s.trayProbeAt = time.Now().Add(2 * time.Second)
		return
	}
	s.noteText = "无法使用通知区域。窗口已保留；可用右上角 × 退出。"
	s.render()
}

func (s *guiState) restoreTray(shellLost bool) {
	if !s.tray.hidden {
		return
	}
	if !s.tray.restore(s.notifyTray, func() bool {
		s.api.showWindow.Call(s.window, 9) // SW_RESTORE
		visible, _, _ := s.trayAPI.isVisible.Call(s.window)
		minimized, _, _ := s.trayAPI.isIconic.Call(s.window)
		return visible != 0 && minimized == 0
	}) {
		// No visible window and no trusted icon: exit instead of stranding
		// an invisible process. There is no operation to cancel in tray mode.
		s.destroy()
		return
	}
	if shellLost {
		s.noteText = "通知区域不可用，已恢复主窗口。节点没有在后台运行任务。"
	} else {
		s.noteText = "已打开主窗口。节点保持空闲，不会自动运行。"
	}
	s.render()
	// Windows may deny activation (e.g. automatic recovery). The window
	// is already restored and can still be selected from the taskbar.
	s.trayAPI.setForeground.Call(s.window)
}

func (s *guiState) checkTray(now time.Time) {
	if s.tray.hidden && !now.Before(s.trayProbeAt) {
		s.trayProbeAt = now.Add(2 * time.Second)
		if !s.notifyTray(guiTrayModify) {
			s.restoreTray(true)
		}
	}
}

func guiTrayEvent(lp uintptr) uint16 {
	if uint16(lp>>16) != guiTrayIconID {
		return 0
	}
	switch event := uint16(lp); event {
	case guiTrayPrimaryMouse, guiTraySelect, guiTrayKeySelect, guiTrayContextMenu:
		return event
	}
	return 0
}

func (s *guiState) trayClick(lp uintptr) {
	if !s.tray.hidden || s.trayMenu {
		return
	}
	switch guiTrayEvent(lp) {
	case guiTrayPrimaryMouse, guiTraySelect, guiTrayKeySelect:
		s.restoreTray(false)
	case guiTrayContextMenu:
		s.trayPopup()
	}
}

func (s *guiState) trayPopup() {
	a, window := s.trayAPI, s.window
	// WM_CONTEXTMENU is not guaranteed to carry anchor coordinates in
	// the shell's callback. Query this icon, including for keyboard use.
	id := guiTrayIdentifier{window: window, id: guiTrayIconID}
	id.size = uint32(unsafe.Sizeof(id))
	var rect [4]int32
	hr, _, _ := a.getRect.Call(uintptr(unsafe.Pointer(&id)), uintptr(unsafe.Pointer(&rect)))
	x, y := rect[0], rect[3]
	if int32(hr) < 0 || rect[2] <= rect[0] || rect[3] <= rect[1] {
		var point [2]int32
		if ok, _, _ := a.getCursorPos.Call(uintptr(unsafe.Pointer(&point[0]))); ok == 0 {
			s.restoreTray(false)
			return
		}
		x, y = point[0], point[1]
	}
	menu, _, _ := a.createMenu.Call()
	if menu == 0 {
		s.restoreTray(false)
		return
	}
	add := func(id uintptr, label string) bool {
		r, _, _ := a.appendMenu.Call(menu, 0, id, uintptr(unsafe.Pointer(guiWide(label))))
		return r != 0
	}
	selection := uintptr(0)
	ready := add(guiTrayReopen, "打开 AetherHub Node") && add(guiTrayExit, "退出 AetherHub Node")
	if ready {
		// Win32's notification menu convention: foreground the owner so
		// clicking elsewhere dismisses it, then post WM_NULL after tracking.
		fg, _, _ := a.setForeground.Call(window)
		ready = fg != 0
	}
	if ready {
		s.trayMenu = true
		const popupFlags = 0x0002 | 0x0080 | 0x0100 // RIGHTBUTTON | NONOTIFY | RETURNCMD
		selection, _, _ = a.trackMenu.Call(menu, popupFlags, uintptr(x), uintptr(y), 0, window, 0)
		s.trayMenu = false
	}
	freed, _, _ := a.destroyMenu.Call(menu)
	if !s.tray.hidden || s.window != window { // tracking may dispatch shutdown or shell loss
		return
	}
	nullPosted, _, _ := a.postMessage.Call(window, 0, 0, 0)
	switch {
	case ready && selection == guiTrayExit:
		s.closeWindow()
	case !ready || freed == 0 || nullPosted == 0 || selection == guiTrayReopen:
		s.restoreTray(false)
	default:
		if !s.notifyTray(guiTraySetFocus) { // restore keyboard focus to the icon after Escape
			s.restoreTray(true)
		}
	}
}
