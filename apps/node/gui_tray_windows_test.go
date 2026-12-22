//go:build windows && aetherhub_node_gui

package main

import (
	"context"
	"reflect"
	"runtime"
	"testing"
	"unsafe"
)

func TestGUITrayWin64Layout(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("the GUI supports Windows amd64 only")
	}
	var data guiNotifyIcon
	var id guiTrayIdentifier
	for name, pair := range map[string][2]uintptr{
		"data size":     {unsafe.Sizeof(data), 976},
		"data HWND":     {unsafe.Offsetof(data.window), 8},
		"callback":      {unsafe.Offsetof(data.callback), 24},
		"icon":          {unsafe.Offsetof(data.icon), 32},
		"tooltip":       {unsafe.Offsetof(data.tip), 40},
		"version union": {unsafe.Offsetof(data.version), 816},
		"GUID":          {unsafe.Offsetof(data.guid), 952},
		"balloon icon":  {unsafe.Offsetof(data.balloonIcon), 968},
		"identifier":    {unsafe.Sizeof(id), 40},
		"identifier id": {unsafe.Offsetof(id.id), 16},
	} {
		if pair[0] != pair[1] {
			t.Errorf("%s: got %d; want %d", name, pair[0], pair[1])
		}
	}
}

func TestGUITrayOnlyExplicitIdleCanEnter(t *testing.T) {
	s := newGUIState(context.Background(), nil)
	if !s.canEnterTray() || s.tray.hidden || s.tray.registered || s.trayAttempted {
		t.Fatal("launch must be visible idle, with no tray setup")
	}
	for _, op := range []guiOperation{guiPairing, guiWorking, guiLoggingOut, guiMeasuring, guiTesting} {
		s.operation = op
		if s.canEnterTray() {
			t.Errorf("active operation %d can enter tray", op)
		}
		// Exercise the command guard without native functions.
		s.command(guiIDTray)
	}
	s.operation = guiIdle
	s.confirmLogout = true
	s.command(guiIDTray)
	s.confirmLogout = false
	s.closing = true
	s.command(guiIDTray)
	s.closing = false
	s.pairingCode = "local-only"
	s.command(guiIDTray)
	s.pairingCode = ""
	s.tray.hidden = true
	// No crafted button command should start a worker behind the icon.
	s.pairStatus = "paired"
	s.command(guiIDStart)
	s.command(guiIDTray)
	if s.trayAttempted || s.operation != guiIdle {
		t.Fatal("an ineligible command reached the tray or worker API")
	}
}

func TestGUITrayEntersOnlyAfterRegistration(t *testing.T) {
	const hide uint32 = 99
	for _, tc := range []struct {
		name  string
		fail  uint32
		calls []uint32
	}{
		{"add rejected", guiTrayAdd, []uint32{guiTrayAdd}},
		{"version rejected", guiTrayVersion, []uint32{guiTrayAdd, guiTrayVersion, guiTrayDelete}},
		{"hide rejected", hide, []uint32{guiTrayAdd, guiTrayVersion, hide, guiTrayDelete}},
		{"success", 100, []uint32{guiTrayAdd, guiTrayVersion, hide}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var state guiTrayState
			var calls []uint32
			notify := func(op uint32) bool { calls = append(calls, op); return op != tc.fail }
			ok := state.enter(notify, func() bool { return notify(hide) })
			wantOK := tc.fail == 100
			if ok != wantOK || state.hidden != wantOK || state.registered != wantOK || !reflect.DeepEqual(calls, tc.calls) {
				t.Fatalf("ok=%v state=%+v calls=%v; want ok=%v calls=%v", ok, state, calls, wantOK, tc.calls)
			}
			if ok && state.enter(notify, func() bool { return notify(hide) }) {
				t.Fatal("duplicate tray entry allowed")
			}
		})
	}
}

func TestGUITrayRestoreBeforeDeleteAndRetryOnExit(t *testing.T) {
	state := guiTrayState{hidden: true, registered: true}
	deleteCalls := 0
	var shown bool
	notify := func(op uint32) bool {
		if op != guiTrayDelete || !shown {
			t.Fatalf("notification op %d before visibility restored", op)
		}
		deleteCalls++
		return deleteCalls > 1 // first delete during missing/changed Explorer
	}
	if state.restore(notify, func() bool { return false }) || !state.hidden || deleteCalls != 0 {
		t.Fatal("failed restoration must preserve the icon until caller explicitly exits")
	}
	if !state.restore(notify, func() bool { shown = true; return true }) || state.hidden || !state.registered {
		t.Fatal("shell disappearance must not strand window; failed delete must remain pending")
	}
	state.remove(notify) // exit
	state.remove(notify) // WM_DESTROY must not repeat successful removal
	if state.registered || deleteCalls != 2 {
		t.Fatalf("expected one retry on exit; got %d delete calls, state %+v", deleteCalls, state)
	}
}

func TestGUITrayVersion4Callbacks(t *testing.T) {
	for _, event := range []uint16{guiTrayPrimaryMouse, guiTraySelect, guiTrayKeySelect, guiTrayContextMenu} {
		if guiTrayEvent((guiTrayIconID<<16)|uintptr(event)) != event {
			t.Errorf("valid callback %#x ignored", event)
		}
		if guiTrayEvent((2<<16)|uintptr(event)) != 0 || guiTrayEvent(uintptr(event)) != 0 {
			t.Errorf("wrong/absent icon ID accepted for %#x", event)
		}
	}
	if guiTrayEvent((guiTrayIconID<<16)|0x0200) != 0 { // WM_MOUSEMOVE
		t.Fatal("hover must not reopen the GUI")
	}
}
