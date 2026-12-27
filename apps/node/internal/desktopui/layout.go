package desktopui

const (
	baseWidth  = 420
	baseHeight = 600
	titleDIP   = 44
)

type rect struct {
	left, top, right, bottom int32
}

func box(x, y, w, h int32) rect { return rect{x, y, x + w, y + h} }
func (r rect) width() int32     { return r.right - r.left }
func (r rect) height() int32    { return r.bottom - r.top }

func (r rect) moved(x, y int32) rect {
	return rect{r.left + x, r.top + y, r.right + x, r.bottom + y}
}

func scale(dip, dpi int32) int32 { return (dip*dpi + 48) / 96 }
func (r rect) scaled(dpi int32) rect {
	return rect{scale(r.left, dpi), scale(r.top, dpi), scale(r.right, dpi), scale(r.bottom, dpi)}
}

type layout struct {
	frame, header, viewport, footer, card, meter rect
	title, instruction, device, code, timer      rect
	primary, secondary, minimize, close, warning rect
	bodyHeight, codeSize                         int32
}

func measure(width, height, dpi int32) layout {
	w, h := width*96/dpi, height*96/dpi
	margin, footerHeight := int32(32), int32(190)
	titleY, deviceY, instructionY := int32(39), int32(124), int32(77)
	cardY, cardHeight, primaryY := int32(168), int32(128), int32(6)
	if h < 565 {
		footerHeight = 142
		titleY, instructionY, deviceY = 14, 52, 100
		cardY, cardHeight, primaryY = 132, 108, 5
	}
	if w < 380 {
		margin = 20
	}
	footerY := max(titleDIP+1, h-footerHeight)
	content := w - 2*margin
	codeSize := int32(36)
	if content < 280 {
		codeSize = min(codeSize, max(18, (content-22)/7))
	}
	l := layout{
		frame: box(0, 0, width, height), header: box(0, 0, w, titleDIP).scaled(dpi),
		viewport:    box(0, titleDIP, w, footerY-titleDIP).scaled(dpi),
		footer:      box(0, footerY, w, h-footerY).scaled(dpi),
		title:       box(margin-4, titleY, content+8, 36).scaled(dpi),
		instruction: box(margin, instructionY, content, 42).scaled(dpi),
		device:      box(margin, deviceY, content, 24).scaled(dpi),
		card:        box(margin, cardY, content, cardHeight).scaled(dpi),
		code:        box(margin+10, cardY+(cardHeight-92)/2, content-20, 49).scaled(dpi),
		timer:       box(margin+12, cardY+cardHeight-36, content-24, 22).scaled(dpi),
		meter:       box(margin, cardY+cardHeight+14, content, 3).scaled(dpi),
		primary:     box(margin-5, footerY+primaryY-5, content+10, 58).scaled(dpi),
		secondary:   box(margin-5, footerY+primaryY+53, content+10, 38).scaled(dpi),
		warning:     box(margin-1, h-44, content+2, 39).scaled(dpi),
		minimize:    box(w-92, 0, 46, titleDIP).scaled(dpi),
		close:       box(w-46, 0, 46, titleDIP).scaled(dpi),
		bodyHeight:  scale(cardY+cardHeight+34, dpi), codeSize: codeSize,
	}
	// Retain the last physical pixel when the client size is fractional in DIP.
	l.viewport.right, l.header.right, l.footer.right = width, width, width
	l.close.right, l.footer.bottom = width, height
	return l
}

func (l layout) maxScroll() int32 { return max(0, l.bodyHeight-l.viewport.height()) }
