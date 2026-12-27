package desktopui

import (
	"context"
	"fmt"
	"runtime"
	"time"
	"unsafe"
)

// Options links the foreground view to its host. OnAction runs on the UI
// thread. Queue work elsewhere and deliver its next snapshot through Updates.
type Options struct {
	Initial  Pairing
	Updates  <-chan Pairing
	OnAction func(Action)
}

// Run opens the native pairing window and pumps messages on an OS thread.
// Cancel ctx to close the view when the host finishes the pairing flow.
func Run(ctx context.Context, options Options) error { return run(ctx, options, nil) }

type controlID uint16

const (
	idPrimary controlID = 101 + iota
	idSecondary
	idMinimize
	idClose
	idTitle
	idInstruction
	idDevice
	idCode
	idTimer
	idWarning
)

const warningText = "请勿分享配对码。\nAetherHub 不会向你索要它。"

type window struct {
	hwnd, body   uintptr
	controls     map[controlID]uintptr
	providers    map[controlID]*uiaElement
	dpi          int32
	layout       layout
	scroll       int32
	fonts        fontSet
	colors       palette
	model        Pairing
	view         presentation
	options      Options
	ctx          context.Context
	now          func() time.Time
	keyboard     bool
	hot          uintptr
	destroyed    bool
	workOverride *rect // Used only by native tests.
}

func run(ctx context.Context, options Options, ready func(*window) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := loadWin32(); err != nil {
		return err
	}
	// A scoped PMv2 context also works when the host already owns other HWNDs.
	previous := win("SetThreadDpiAwarenessContext", ^uintptr(3))
	if previous == 0 {
		return fmt.Errorf("enable Per-Monitor DPI Awareness V2")
	}
	defer win("SetThreadDpiAwarenessContext", previous)
	stopGraphics, err := startGraphics()
	if err != nil {
		return err
	}
	defer stopGraphics()
	w := &window{
		ctx: ctx, options: options, model: options.Initial, now: time.Now,
		controls: make(map[controlID]uintptr), providers: make(map[controlID]*uiaElement),
		colors: systemPalette(), keyboard: true,
	}
	work, err := monitorWork(0)
	if err != nil {
		return err
	}
	w.hwnd = createWindow(windowClassName, "AetherHub · 等待授权", windowStyle, box(work.left, work.top, baseWidth, baseHeight), 0, 0)
	if w.hwnd == 0 {
		return fmt.Errorf("create AetherHub pairing HWND")
	}
	defer func() {
		// A readiness failure happens before the pump and must not post WM_QUIT.
		targets.Delete(w.hwnd)
		if !w.destroyed {
			win("DestroyWindow", w.hwnd)
		}
		targets.Delete(w.body)
		w.fonts.close()
	}()
	if err := w.createControls(); err != nil {
		return err
	}
	w.dpi = int32(win("GetDpiForWindow", w.hwnd))
	if w.dpi == 0 {
		return fmt.Errorf("GetDpiForWindow")
	}
	width, height := min(scale(baseWidth, w.dpi), work.width()), min(scale(baseHeight, w.dpi), work.height())
	move(w.hwnd, box(work.left+(work.width()-width)/2, work.top+(work.height()-height)/2, width, height))
	w.relayout()
	w.refresh()
	if win("SetTimer", w.hwnd, 1, 100, 0) == 0 {
		return fmt.Errorf("start window timer")
	}
	targets.Store(w.hwnd, w)
	if ready != nil {
		if err := ready(w); err != nil {
			return err
		}
	}
	win("ShowWindow", w.hwnd, 1)
	win("UpdateWindow", w.hwnd)
	for {
		var msg message
		switch int32(win("GetMessageW", uintptr(unsafe.Pointer(&msg)), 0, 0, 0)) {
		case -1:
			return fmt.Errorf("GetMessageW")
		case 0:
			return nil
		}
		if msg.id == 0x0201 && w.owns(msg.window) { // WM_LBUTTONDOWN
			w.keyboard = false
			w.redraw()
		}
		if !w.keyMessage(msg) {
			win("TranslateMessage", uintptr(unsafe.Pointer(&msg)))
			win("DispatchMessageW", uintptr(unsafe.Pointer(&msg)))
		}
	}
}

func (w *window) createControls() error {
	w.body = createWindow(bodyClassName, "", wsChild|wsVisible|wsClipChildren|wsClipSiblings, rect{}, w.hwnd, 0)
	if w.body == 0 {
		return fmt.Errorf("create pairing content viewport")
	}
	targets.Store(w.body, w)
	for id := idPrimary; id <= idWarning; id++ {
		class, style, parent := "STATIC", uintptr(0), w.body
		if id <= idClose {
			class, style, parent = "BUTTON", wsTabStop, w.hwnd // BS_PUSHBUTTON
		} else if id == idWarning {
			parent = w.hwnd
		}
		child := createWindow(class, "", style|wsChild|wsVisible|wsClipSiblings, rect{}, parent, uintptr(id))
		if child == 0 {
			return fmt.Errorf("create %s control %d", class, id)
		}
		w.controls[id] = child
		targets.Store(child, w)
		if win("SetWindowSubclass", child, subclass, uintptr(id), 0) == 0 {
			targets.Delete(child)
			return fmt.Errorf("subclass %s control %d", class, id)
		}
	}
	setText(w.controls[idMinimize], "最小化")
	setText(w.controls[idClose], "关闭")
	setText(w.controls[idWarning], warningText)
	return nil
}

func (w *window) relayout() {
	var client rect
	win("GetClientRect", w.hwnd, uintptr(unsafe.Pointer(&client)))
	if w.dpi == 0 || client.width() == 0 || client.height() == 0 {
		return
	}
	w.layout = measure(client.width(), client.height(), w.dpi)
	w.fonts.ensure(w.dpi, w.layout.codeSize)
	w.scroll = min(w.scroll, w.layout.maxScroll())
	move(w.body, w.layout.viewport)
	for id, r := range map[controlID]rect{
		idPrimary: w.layout.primary, idSecondary: w.layout.secondary, idWarning: w.layout.warning,
		idMinimize: w.layout.minimize, idClose: w.layout.close,
	} {
		move(w.controls[id], r)
	}
	w.positionBody()
	w.redraw()
}

func (w *window) positionBody() {
	for id, r := range map[controlID]rect{
		idTitle: w.layout.title, idInstruction: w.layout.instruction, idDevice: w.layout.device,
		idCode: w.layout.code, idTimer: w.layout.timer,
	} {
		move(w.controls[id], r.moved(0, -w.scroll))
	}
}

func (w *window) scrollTo(target int32) {
	offset := min(max(0, target), w.layout.maxScroll())
	if w.scroll != offset {
		w.scroll = offset
		w.positionBody()
		w.redraw()
	}
}

func (w *window) redraw() {
	win("InvalidateRect", w.hwnd, 0, 0)
	win("InvalidateRect", w.body, 0, 0)
	for _, child := range w.controls {
		win("InvalidateRect", child, 0, 0)
	}
}

func (w *window) refresh() {
	next := w.model.view(w.now())
	if next == w.view {
		return
	}
	old := w.view
	if next.fraction != old.fraction {
		if w.progressWidth(next.fraction) != w.progressWidth(old.fraction) {
			r := w.layout.meter.moved(0, -w.scroll)
			win("InvalidateRect", w.body, uintptr(unsafe.Pointer(&r)), 0)
		}
		old.fraction = next.fraction
	}
	if next.timer != old.timer {
		win("InvalidateRect", w.controls[idTimer], 0, 0)
		old.timer = next.timer
	}
	if next == old {
		w.view = next
		return
	}
	for _, text := range []struct {
		id       controlID
		old, new string
	}{
		{idTitle, w.view.title, next.title}, {idInstruction, w.view.instruction, next.instruction},
		{idDevice, w.view.device, next.device}, {idCode, w.view.code, next.code},
		{idTimer, w.view.announcement, next.announcement},
		{idPrimary, w.view.primary, next.primary}, {idSecondary, w.view.secondary, next.secondary},
	} {
		if text.old != text.new {
			setText(w.controls[text.id], text.new)
			if text.id == idTimer {
				win("NotifyWinEvent", 0x800c, w.controls[idTimer], uintptr(uint32(0xfffffffc)), 0) // NAMECHANGE, OBJID_CLIENT
				if win("UiaClientsAreListening") != 0 {
					if provider := w.provider(idTimer); provider != nil {
						win("UiaRaiseAutomationEvent", uintptr(unsafe.Pointer(provider)), uiaLiveRegionEvent)
					}
				}
			}
		}
	}
	w.view = next
	if next.title != old.title {
		w.scrollTo(0)
	}
	focused := win("GetFocus")
	for id, action := range map[controlID]ActionKind{idPrimary: next.main, idSecondary: next.other} {
		enabled := action != NoAction && w.options.OnAction != nil
		win("EnableWindow", w.controls[id], boolWord(enabled))
	}
	if focused != 0 && win("IsWindowEnabled", focused) == 0 {
		w.focusNext(0, false)
	}
	w.redraw()
}

func boolWord(value bool) uintptr {
	if value {
		return 1
	}
	return 0
}

func (w *window) activate(primary bool) {
	expected := w.view.other
	if primary {
		expected = w.view.main
	}
	request := w.model.action(w.now(), primary)
	w.refresh()
	if request.Kind == NoAction || request.Kind != expected || w.options.OnAction == nil {
		return
	}
	switch request.Kind {
	case Cancel:
		w.model.Phase = Cancelling
	case RequestNew:
		w.model.Phase = Requesting
	case Retry:
		w.model.Phase = Retrying
	}
	w.refresh()
	w.options.OnAction(request)
}

func (w *window) focusNext(current uintptr, reverse bool) {
	order := []controlID{idPrimary, idSecondary, idMinimize, idClose}
	if reverse {
		order = []controlID{idClose, idMinimize, idSecondary, idPrimary}
	}
	var next int
	for i, id := range order {
		if w.controls[id] == current {
			next = i + 1
		}
	}
	for i := range order {
		hwnd := w.controls[order[(next+i)%len(order)]]
		if win("IsWindowEnabled", hwnd) != 0 {
			win("SetFocus", hwnd)
			w.redraw()
			return
		}
	}
}

func (w *window) keyMessage(m message) bool {
	if m.id != wmKeyDown || !w.owns(m.window) {
		return false
	}
	w.keyboard = true
	switch m.wParam {
	case 9:
		w.focusNext(win("GetFocus"), int16(win("GetKeyState", 0x10)) < 0) // Tab/Shift+Tab
	case 13:
		for _, id := range []controlID{idSecondary, idMinimize, idClose} {
			if win("GetFocus") == w.controls[id] {
				w.command(id)
				return true
			}
		}
		w.activate(true)
	case 27:
		w.activate(false)
	case 0x21: // Page Up
		w.scrollTo(w.scroll - w.layout.viewport.height())
	case 0x22: // Page Down
		w.scrollTo(w.scroll + w.layout.viewport.height())
	case 0x23:
		w.scrollTo(w.layout.maxScroll()) // End
	case 0x24:
		w.scrollTo(0) // Home
	default:
		w.redraw()
		return false
	}
	return true
}

func (w *window) owns(hwnd uintptr) bool {
	if hwnd == w.hwnd || hwnd == w.body {
		return true
	}
	for _, child := range w.controls {
		if hwnd == child {
			return true
		}
	}
	return false
}

func (w *window) command(id controlID) {
	if win("IsWindowEnabled", w.controls[id]) == 0 {
		return
	}
	switch id {
	case idPrimary:
		w.activate(true)
	case idSecondary:
		w.activate(false)
	case idMinimize:
		win("ShowWindow", w.hwnd, 6)
	case idClose:
		win("DestroyWindow", w.hwnd)
	}
}

func (w *window) tick() {
	if w.ctx.Err() != nil {
		win("DestroyWindow", w.hwnd)
		return
	}
	select {
	case update, open := <-w.options.Updates:
		if open {
			w.model = update
		} else {
			w.options.Updates = nil
		}
	default:
	}
	var cursor point
	if win("GetCursorPos", uintptr(unsafe.Pointer(&cursor))) != 0 {
		var hot uintptr
		packed := uintptr(uint64(uint32(cursor.x)) | uint64(uint32(cursor.y))<<32)
		hit := win("WindowFromPoint", packed)
		for id := idPrimary; id <= idClose; id++ {
			if child := w.controls[id]; hit == child {
				hot = child
				break
			}
		}
		if hot != w.hot {
			w.hot = hot
			w.redraw()
		}
	}
	w.refresh()
}

func (w *window) workArea() (rect, error) {
	if w.workOverride != nil {
		return *w.workOverride, nil
	}
	return monitorWork(w.hwnd)
}

func (w *window) dpiChanged(dpi int32, suggested rect) {
	if dpi <= 0 {
		return
	}
	w.dpi = dpi
	// Move to the suggested monitor first. MonitorFromWindow now identifies
	// the destination even if it differs from the window's original monitor.
	move(w.hwnd, suggested)
	if work, err := w.workArea(); err == nil {
		if clamped := clampToWork(suggested, work); clamped != suggested {
			move(w.hwnd, clamped)
		}
	}
	w.relayout()
}

func (w *window) fitWorkArea() {
	if win("IsIconic", w.hwnd) != 0 {
		return
	}
	work, err := w.workArea()
	if err != nil {
		return
	}
	var bounds rect
	if win("GetWindowRect", w.hwnd, uintptr(unsafe.Pointer(&bounds))) != 0 {
		if fit := clampToWork(bounds, work); fit != bounds {
			move(w.hwnd, fit)
		}
	}
}

func windowProc(hwnd uintptr, msg uint32, wp, lp uintptr) uintptr {
	if target, ok := targets.Load(hwnd); ok {
		return target.(*window).handle(hwnd, msg, wp, lp)
	}
	if msg == wmNCSize {
		return 0
	}
	return win("DefWindowProcW", hwnd, uintptr(msg), wp, lp)
}

func (w *window) provider(id controlID) *uiaElement {
	p := w.providers[id]
	if p == nil {
		p = newUIAElement(w.controls[id], id)
		w.providers[id] = p
	}
	return p
}

func childWindowProc(hwnd uintptr, msg uint32, wp, lp, id, _ uintptr) uintptr {
	target, ok := targets.Load(hwnd)
	if !ok {
		return win("DefSubclassProc", hwnd, uintptr(msg), wp, lp)
	}
	w := target.(*window)
	control := controlID(id)
	switch msg {
	case wmNCDestroy:
		if provider := w.providers[control]; provider != nil {
			delete(w.providers, control)
			provider.disconnect()
		}
		targets.Delete(hwnd)
		win("RemoveWindowSubclass", hwnd, subclass, id)
	case wmGetObject:
		if int32(lp) == uiaRootObjectID {
			if provider := w.provider(control); provider != nil {
				return win("UiaReturnRawElementProvider", hwnd, wp, lp, uintptr(unsafe.Pointer(provider)))
			}
		}
	case wmErase:
		return 1
	case wmPaint, wmPrintClient:
		dc := wp
		if msg == wmPaint {
			var info paintInfo
			dc = win("BeginPaint", hwnd, uintptr(unsafe.Pointer(&info)))
			defer win("EndPaint", hwnd, uintptr(unsafe.Pointer(&info)))
		}
		var bounds rect
		win("GetClientRect", hwnd, uintptr(unsafe.Pointer(&bounds)))
		w.drawControl(dc, control, bounds, w.controlState(control))
		return 0
	}
	result := win("DefSubclassProc", hwnd, uintptr(msg), wp, lp)
	switch msg {
	case wmSetFocus, 0x0008, 0x000a, 0x000c, 0x00f3, 0x0200, 0x0201, 0x0202, 0x0215:
		// The native class maintains focus, pressed state and accessibility.
		// Repaint after its synchronous drawing on input or state changes.
		win("InvalidateRect", hwnd, 0, 0)
		win("UpdateWindow", hwnd)
	}
	return result
}

func (w *window) handle(hwnd uintptr, msg uint32, wp, lp uintptr) uintptr {
	body := hwnd == w.body
	switch msg {
	case wmNCSize, wmErase:
		return 0
	case wmPaint:
		w.paint(hwnd, body)
		return 0
	case wmPrintClient:
		if !body {
			w.printClient(wp)
			return 1
		}
	case wmMouseWheel:
		w.scrollTo(w.scroll - int32(int16(wp>>16))*scale(42, w.dpi)/120)
		return 0
	case 0x0201: // WM_LBUTTONDOWN
		w.keyboard = false
		if body && int32(int16(lp)) >= w.layout.viewport.width()-scale(20, w.dpi) {
			step := w.layout.viewport.height()
			if int32(int16(lp>>16)) < w.scrollThumb().top {
				step = -step
			}
			w.scrollTo(w.scroll + step)
		}
	case wmCommand:
		id := controlID(wp)
		if lp != 0 && lp == w.controls[id] && wp>>16 == 0 {
			w.command(id)
			return 0
		}
	}
	if !body {
		switch msg {
		case wmSetFocus:
			w.focusNext(0, false)
			return 0
		case wmGetMinMaxInfo:
			m := (*limits)(*(*unsafe.Pointer)(unsafe.Pointer(&lp)))
			dpi := max(96, w.dpi)
			area, err := w.workArea()
			if err == nil {
				m.minTrack.x = min(scale(290, dpi), area.width())
				m.minTrack.y = min(scale(345, dpi), area.height())
				m.maxTrack = point{area.width(), area.height()}
			}
			return 0
		case wmNCHitTest:
			return w.hitTest(lp)
		case wmSize:
			if wp != 1 { // SIZE_MINIMIZED
				w.relayout()
			}
			return 0
		case wmDPIChanged:
			r := *(*rect)(*(*unsafe.Pointer)(unsafe.Pointer(&lp)))
			w.dpiChanged(int32(uint16(wp)), r)
			return 0
		case wmSettingChange, wmSysColorChange, wmDisplayChange:
			w.colors = systemPalette()
			if msg != wmSysColorChange {
				w.fitWorkArea()
			}
			w.redraw()
		case wmExitSizeMove:
			w.fitWorkArea()
		case wmTimer:
			w.tick()
			return 0
		case wmClose:
			win("DestroyWindow", w.hwnd)
			return 0
		case wmDestroy:
			w.destroyed = true
			win("KillTimer", w.hwnd, 1)
			win("PostQuitMessage", 0)
			return 0
		}
	}
	return win("DefWindowProcW", hwnd, uintptr(msg), wp, lp)
}

func (w *window) hitTest(lp uintptr) uintptr {
	var outer rect
	win("GetWindowRect", w.hwnd, uintptr(unsafe.Pointer(&outer)))
	x, y := int32(int16(lp)), int32(int16(lp>>16))
	edge := scale(5, w.dpi)
	left, right := x < outer.left+edge, x >= outer.right-edge
	top, bottom := y < outer.top+edge, y >= outer.bottom-edge
	switch {
	case top && left:
		return 13
	case top && right:
		return 14
	case bottom && left:
		return 16
	case bottom && right:
		return 17
	case left:
		return 10
	case right:
		return 11
	case top:
		return 12
	case bottom:
		return 15
	case y < outer.top+w.layout.header.height() && x < outer.left+w.layout.minimize.left:
		return 2 // HTCAPTION
	default:
		return 1 // HTCLIENT
	}
}
