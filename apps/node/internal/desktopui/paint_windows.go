package desktopui

import (
	"fmt"
	"math"
	"unsafe"
)

type color uint32

func (c color) bgr() uintptr  { return uintptr(c>>16 | c&0xff00 | (c&255)<<16) }
func (c color) argb() uintptr { return uintptr(c | 0xff000000) }

type palette struct {
	window, card, raised, line, text, muted, dim color
	accent, hover, pressed, onAccent, warn       color
	highContrast                                 bool
}

func brandPalette() palette {
	return palette{
		window: 0x121212, card: 0x191919, raised: 0x232323, line: 0x333333,
		text: 0xf5f5f5, muted: 0xa1a1aa, dim: 0x8b8b94,
		accent: 0xd0ff00, hover: 0xdcff3d, pressed: 0xb4dd00, onAccent: 0x161a00, warn: 0xffc069,
	}
}

func systemPalette() palette {
	hc := highContrast{size: uint32(unsafe.Sizeof(highContrast{}))}
	if win("SystemParametersInfoW", 0x0042, uintptr(hc.size), uintptr(unsafe.Pointer(&hc)), 0) == 0 || hc.flags&1 == 0 {
		return brandPalette()
	}
	system := func(index uintptr) color { return color(color(win("GetSysColor", index)).bgr()) }
	return contrastPalette(system(5), system(8), system(17), system(13), system(14))
}

func contrastPalette(bg, text, disabled, highlight, highlighted color) palette {
	return palette{
		window: bg, card: bg, raised: bg, line: text, text: text, muted: text, dim: disabled,
		accent: highlight, hover: highlight, pressed: highlight, onAccent: highlighted, warn: text,
		highContrast: true,
	}
}

type fontSet struct {
	dpi, codeSize                                        int32
	head, small, label, body, brand, badge, code, struck uintptr
}

func (f *fontSet) ensure(dpi, codeSize int32) {
	if dpi == f.dpi && codeSize == f.codeSize {
		return
	}
	f.close()
	f.dpi, f.codeSize = dpi, codeSize
	create := func(size int32, weight uintptr, strike bool, face string) uintptr {
		return win("CreateFontW", uintptr(-scale(size, dpi)), 0, 0, 0, weight, 0, 0, boolWord(strike),
			1, 0, 0, 5, 0, uintptr(unsafe.Pointer(wide(face))))
	}
	f.head = create(24, 600, false, "Microsoft YaHei UI")
	f.small = create(13, 400, false, "Microsoft YaHei UI")
	f.label = create(15, 600, false, "Microsoft YaHei UI")
	f.body = create(14, 400, false, "Microsoft YaHei UI")
	f.brand = create(16, 600, false, "Segoe UI")
	f.badge = create(10, 400, false, "Microsoft YaHei UI")
	f.code = create(codeSize, 600, false, "Consolas")
	f.struck = create(codeSize, 600, true, "Consolas")
}

func (f *fontSet) close() {
	for _, font := range []uintptr{f.head, f.small, f.label, f.body, f.brand, f.badge, f.code, f.struck} {
		if font != 0 {
			win("DeleteObject", font)
		}
	}
	*f = fontSet{}
}

func startGraphics() (func(), error) {
	input := struct {
		version                  uint32
		debugCallback            uintptr
		suppressThread, external int32
	}{version: 1, external: 1}
	var token uintptr
	if status := win("GdiplusStartup", uintptr(unsafe.Pointer(&token)), uintptr(unsafe.Pointer(&input)), 0); status != 0 {
		return nil, fmt.Errorf("GdiplusStartup status %d", status)
	}
	return func() { win("GdiplusShutdown", token) }, nil
}

type canvas struct {
	dc, graphics uintptr
	dpi          int32
}

func newCanvas(dc uintptr, dpi int32) canvas {
	c := canvas{dc: dc, dpi: dpi}
	win("GdipCreateFromHDC", dc, uintptr(unsafe.Pointer(&c.graphics)))
	if c.graphics != 0 {
		win("GdipSetSmoothingMode", c.graphics, 4) // AntiAlias
		win("GdipSetPixelOffsetMode", c.graphics, 4)
	}
	return c
}

func (c canvas) close() {
	if c.graphics != 0 {
		win("GdipDeleteGraphics", c.graphics)
	}
}

func (c canvas) fill(r rect, col color) {
	brush := win("CreateSolidBrush", col.bgr())
	if brush != 0 {
		win("FillRect", c.dc, uintptr(unsafe.Pointer(&r)), brush)
		win("DeleteObject", brush)
	}
}

func (c canvas) round(r rect, radius int32, col color) {
	if r.width() <= 0 || r.height() <= 0 {
		return
	}
	if c.graphics == 0 {
		c.fill(r, col)
		return
	}
	d := min(r.width(), r.height(), 2*max(1, scale(radius, c.dpi)))
	var path, brush uintptr
	if win("GdipCreatePath", 0, uintptr(unsafe.Pointer(&path))) != 0 {
		return
	}
	defer win("GdipDeletePath", path)
	if win("GdipCreateSolidFill", col.argb(), uintptr(unsafe.Pointer(&brush))) != 0 {
		return
	}
	defer win("GdipDeleteBrush", brush)
	for _, corner := range []struct {
		x, y  int32
		angle float32
	}{{r.left, r.top, 180}, {r.right - d, r.top, 270}, {r.right - d, r.bottom - d, 0}, {r.left, r.bottom - d, 90}} {
		win("GdipAddPathArcI", path, uintptr(corner.x), uintptr(corner.y), uintptr(d), uintptr(d),
			uintptr(math.Float32bits(corner.angle)), uintptr(math.Float32bits(90)))
	}
	win("GdipClosePathFigure", path)
	win("GdipFillPath", c.graphics, brush, path)
	win("GdipFlush", c.graphics, 1)
}

func (c canvas) line(points []point, width int32, col color) {
	if c.graphics == 0 {
		return
	}
	var pen uintptr
	if win("GdipCreatePen1", col.argb(), uintptr(math.Float32bits(float32(scale(width, c.dpi)))), 2, uintptr(unsafe.Pointer(&pen))) == 0 {
		win("GdipSetPenStartCap", pen, 2)
		win("GdipSetPenEndCap", pen, 2)
		win("GdipSetPenLineJoin", pen, 2)
		win("GdipDrawLinesI", c.graphics, pen, uintptr(unsafe.Pointer(&points[0])), uintptr(len(points)))
		win("GdipFlush", c.graphics, 1)
		win("GdipDeletePen", pen)
	}
}

func (c canvas) dot(r rect, col color) {
	if c.graphics == 0 {
		return
	}
	var brush uintptr
	if win("GdipCreateSolidFill", col.argb(), uintptr(unsafe.Pointer(&brush))) == 0 {
		win("GdipFillEllipseI", c.graphics, brush, uintptr(r.left), uintptr(r.top), uintptr(r.width()), uintptr(r.height()))
		win("GdipFlush", c.graphics, 1)
		win("GdipDeleteBrush", brush)
	}
}

func (c canvas) text(r rect, value string, font uintptr, col color, flags uintptr) {
	old := win("SelectObject", c.dc, font)
	defer win("SelectObject", c.dc, old)
	win("SetBkMode", c.dc, 1)
	win("SetTextColor", c.dc, col.bgr())
	win("DrawTextW", c.dc, uintptr(unsafe.Pointer(wide(value))), ^uintptr(0), uintptr(unsafe.Pointer(&r)), flags|0x0800) // DT_NOPREFIX
}

func (c canvas) wrapped(r rect, value string, font uintptr, col color) {
	calculated := r
	old := win("SelectObject", c.dc, font)
	win("DrawTextW", c.dc, uintptr(unsafe.Pointer(wide(value))), ^uintptr(0), uintptr(unsafe.Pointer(&calculated)), 0x0c11)
	win("SelectObject", c.dc, old)
	r.top += max(0, (r.height()-calculated.height())/2)
	c.text(r, value, font, col, 0x11) // DT_CENTER | DT_WORDBREAK
}

func inset(r rect, by int32) rect {
	return rect{r.left + by, r.top + by, r.right - by, r.bottom - by}
}

func (w *window) paint(hwnd uintptr, body bool) {
	var info paintInfo
	dc := win("BeginPaint", hwnd, uintptr(unsafe.Pointer(&info)))
	defer win("EndPaint", hwnd, uintptr(unsafe.Pointer(&info)))
	var r rect
	win("GetClientRect", hwnd, uintptr(unsafe.Pointer(&r)))
	if r.width() <= 0 || r.height() <= 0 {
		return
	}
	buffer := newSurface(dc, r.width(), r.height())
	if buffer != nil {
		defer buffer.close()
		w.drawBackground(buffer.dc, r, body)
		win("BitBlt", dc, 0, 0, uintptr(r.width()), uintptr(r.height()), buffer.dc, 0, 0, 0x00cc0020)
		return
	}
	w.drawBackground(dc, r, body)
}

func (w *window) drawBackground(dc uintptr, bounds rect, body bool) {
	c := newCanvas(dc, w.dpi)
	defer c.close()
	p := w.colors
	c.fill(bounds, p.window)
	if body {
		card := w.layout.card.moved(0, -w.scroll)
		c.round(card, 16, p.line)
		c.round(inset(card, scale(1, w.dpi)), 15, p.card)
		meter := w.layout.meter.moved(0, -w.scroll)
		c.round(meter, 2, p.line)
		fill := meter
		fill.right = fill.left + w.progressWidth(w.view.fraction)
		ink := p.accent
		if w.view.urgent {
			ink = p.warn
		}
		c.round(fill, 2, ink)
		if w.layout.maxScroll() > 0 {
			c.round(w.scrollThumb(), 2, p.muted)
		}
		return
	}
	s := func(n int32) int32 { return scale(n, w.dpi) }
	mark := p.accent
	if p.highContrast {
		mark = p.text
	}
	c.line([]point{{s(18), s(30)}, {s(26), s(14)}, {s(34), s(30)}}, 2, mark)
	c.dot(box(s(24), s(24), s(4), s(4)), mark)
	c.text(box(41, 0, 98, titleDIP).scaled(w.dpi), "AetherHub", w.fonts.brand, p.text, 0x24)
	badge := box(140, 11, 101, 23).scaled(w.dpi)
	if badge.right+s(5) <= w.layout.minimize.left {
		c.round(badge, 8, p.line)
		c.round(inset(badge, s(1)), 7, p.card)
		c.text(badge, "Windows 内测", w.fonts.small, p.muted, 0x25)
	} else {
		label := box(129, 0, 74, titleDIP).scaled(w.dpi)
		label.right = min(label.right, w.layout.minimize.left)
		c.text(label, "Windows 内测", w.fonts.badge, p.muted, 0x25)
	}
	c.fill(box(0, w.layout.header.bottom-s(1), bounds.width(), s(1)), p.line)
}

func (w *window) progressWidth(fraction float64) int32 {
	return int32(math.Round(float64(w.layout.meter.width()) * fraction))
}

func (w *window) scrollThumb() rect {
	viewport := w.layout.viewport
	gutter := scale(7, w.dpi)
	track := max(1, viewport.height()-2*gutter)
	height := max(scale(24, w.dpi), track*viewport.height()/max(1, w.layout.bodyHeight))
	top := gutter + w.scroll*(track-height)/max(1, w.layout.maxScroll())
	return box(viewport.width()-2*gutter, top, scale(4, w.dpi), height)
}

func (w *window) drawControl(dc uintptr, id controlID, r rect, state uint32) {
	c := newCanvas(dc, w.dpi)
	defer c.close()
	p, v, f := w.colors, w.view, w.fonts
	if id <= idClose {
		w.drawButton(c, id, r, state)
		return
	}
	background := p.window
	if id == idCode || id == idTimer {
		background = p.card
	}
	c.fill(r, background)
	switch id {
	case idTitle:
		c.text(r, v.title, f.head, p.text, 0x25)
	case idInstruction:
		c.wrapped(r, v.instruction, f.body, p.muted)
	case idDevice:
		c.text(r, v.device, f.small, p.muted, 0x8025) // DT_END_ELLIPSIS
	case idCode:
		if v.stale {
			c.text(r, v.code, f.struck, p.dim, 0x25)
		} else {
			c.text(r, v.code, f.code, p.text, 0x25)
		}
	case idTimer:
		ink := p.muted
		if v.urgent {
			ink = p.warn
		}
		c.text(r, v.timer, f.body, ink, 0x25)
	case idWarning:
		c.wrapped(r, warningText, f.small, p.muted)
	}
}

func (w *window) drawButton(c canvas, id controlID, r rect, state uint32) {
	p := w.colors
	focused := state&0x10 != 0 && w.keyboard
	disabled := state&4 != 0
	hot, pressed := w.hot == w.controls[id] && !disabled, state&1 != 0
	c.fill(r, p.window)
	if id >= idMinimize {
		w.drawCaptionButton(c, id, r, hot || pressed, focused)
		return
	}
	s := func(n int32) int32 { return scale(n, w.dpi) }
	face := inset(r, s(5))
	if focused {
		ink := p.accent
		if p.highContrast {
			ink = p.text
		}
		c.round(r, 16, ink)
		c.round(inset(r, s(2)), 14, p.window)
	}
	if id == idSecondary {
		ink := p.muted
		if hot || pressed {
			ink = p.text
			c.round(face, 10, p.raised)
		}
		if disabled {
			ink = p.dim
		}
		c.text(face, w.view.secondary, w.fonts.body, ink, 0x25)
		return
	}
	background, ink := p.accent, p.onAccent
	switch {
	case disabled:
		background, ink = p.raised, p.dim
	case pressed:
		background = p.pressed
	case hot:
		background = p.hover
	}
	if p.highContrast && disabled {
		c.round(face, 12, p.line)
		face = inset(face, s(1))
	}
	c.round(face, 12, background)
	c.text(face, w.view.primary, w.fonts.label, ink, 0x25)
}

func (w *window) controlState(id controlID) uint32 {
	hwnd := w.controls[id]
	var state uint32
	if win("GetFocus") == hwnd {
		state |= 0x10
	}
	if win("IsWindowEnabled", hwnd) == 0 {
		state |= 4
	}
	if id <= idClose && win("SendMessageW", hwnd, 0x00f2, 0, 0)&4 != 0 { // BM_GETSTATE, BST_PUSHED
		state |= 1
	}
	return state
}

func (w *window) drawCaptionButton(c canvas, id controlID, r rect, hot, focused bool) {
	p := w.colors
	s := func(n int32) int32 { return scale(n, w.dpi) }
	c.fill(box(r.left, r.bottom-s(1), r.width(), s(1)), p.line)
	ink := p.muted
	if focused {
		c.round(inset(r, s(3)), 8, p.text)
		c.round(inset(r, s(5)), 6, p.window)
	}
	if hot {
		if p.highContrast {
			c.round(inset(r, s(5)), 6, p.accent)
			ink = p.onAccent
		} else {
			c.round(inset(r, s(5)), 6, p.raised)
			ink = p.text
		}
	}
	x, y := (r.left+r.right)/2, (r.top+r.bottom)/2
	d := s(5)
	if id == idClose {
		c.line([]point{{x - d, y + d}, {x + d, y - d}}, 1, ink)
		c.line([]point{{x - d, y - d}, {x + d, y + d}}, 1, ink)
	} else {
		c.line([]point{{x - d, y + s(3)}, {x + d, y + s(3)}}, 1, ink)
	}
}
