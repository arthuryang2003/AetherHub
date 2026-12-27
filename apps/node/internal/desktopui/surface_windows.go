package desktopui

import "unsafe"

type bitmapInfo struct {
	size          uint32
	width, height int32
	planes, bits  uint16
	compression   uint32
	imageSize     uint32
	xppm, yppm    int32
	used, needed  uint32
}

type surface struct {
	dc, bitmap, old uintptr
	pixels          unsafe.Pointer
}

func newSurface(parent uintptr, width, height int32) *surface {
	if width <= 0 || height <= 0 {
		return nil
	}
	s := &surface{dc: win("CreateCompatibleDC", parent)}
	if s.dc == 0 {
		return nil
	}
	info := bitmapInfo{size: uint32(unsafe.Sizeof(bitmapInfo{})), width: width, height: -height, planes: 1, bits: 32}
	s.bitmap = win("CreateDIBSection", s.dc, uintptr(unsafe.Pointer(&info)), 0, uintptr(unsafe.Pointer(&s.pixels)), 0, 0)
	if s.bitmap == 0 {
		win("DeleteDC", s.dc)
		return nil
	}
	s.old = win("SelectObject", s.dc, s.bitmap)
	return s
}

func (s *surface) close() {
	win("SelectObject", s.dc, s.old)
	win("DeleteObject", s.bitmap)
	win("DeleteDC", s.dc)
}

// printClient handles WM_PRINTCLIENT for this window only. Composite the same
// paint routines as WM_PAINT, including viewport clipping and HWND
// focus/disabled state. No pixels are read from another window or the screen.
func (w *window) printClient(dc uintptr) {
	l := w.layout
	w.drawBackground(dc, l.frame, false)
	layer := func(bounds, clip rect, paint func(uintptr, rect)) {
		visible := rect{
			max(bounds.left, clip.left), max(bounds.top, clip.top),
			min(bounds.right, clip.right), min(bounds.bottom, clip.bottom),
		}
		if visible.width() <= 0 || visible.height() <= 0 {
			return
		}
		buffer := newSurface(dc, bounds.width(), bounds.height())
		if buffer == nil {
			return
		}
		defer buffer.close()
		paint(buffer.dc, box(0, 0, bounds.width(), bounds.height()))
		win("BitBlt", dc, uintptr(visible.left), uintptr(visible.top), uintptr(visible.width()), uintptr(visible.height()),
			buffer.dc, uintptr(visible.left-bounds.left), uintptr(visible.top-bounds.top), 0x00cc0020)
	}
	layer(l.viewport, l.frame, func(dc uintptr, bounds rect) { w.drawBackground(dc, bounds, true) })
	for id, r := range map[controlID]rect{
		idTitle: l.title, idInstruction: l.instruction, idDevice: l.device, idCode: l.code, idTimer: l.timer,
		idPrimary: l.primary, idSecondary: l.secondary, idMinimize: l.minimize, idClose: l.close, idWarning: l.warning,
	} {
		clip := l.frame
		if id >= idTitle && id < idWarning {
			r = r.moved(l.viewport.left, l.viewport.top-w.scroll)
			clip = l.viewport
		}
		layer(r, clip, func(dc uintptr, bounds rect) { w.drawControl(dc, id, bounds, w.controlState(id)) })
	}
}
