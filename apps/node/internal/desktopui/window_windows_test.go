package desktopui

import (
	"context"
	"fmt"
	"image"
	imagecolor "image/color"
	"image/png"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

func TestNativePairingWindow(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var actions []Action
	capture := func(w *window, filename string) *image.RGBA {
		t.Helper()
		img, err := nativeImage(w)
		if err != nil {
			t.Fatal(err)
		}
		if os.Getenv("AETHER_DESKTOPUI_EVIDENCE") == "1" {
			if err := saveNativeImage(filename, img); err != nil {
				t.Fatal(err)
			}
		}
		return img
	}
	err := run(ctx, Options{Initial: testPairing(), OnAction: func(action Action) {
		actions = append(actions, action)
		if action.Kind == Cancel {
			cancel()
		}
	}}, func(w *window) error {
		now := testTime
		w.now = func() time.Time { return now }
		w.refresh()
		win("ShowWindow", w.hwnd, 1)
		win("UpdateWindow", w.hwnd)
		realDPI := win("GetDpiForWindow", w.hwnd)
		awareness := win("GetWindowDpiAwarenessContext", w.hwnd)
		if win("AreDpiAwarenessContextsEqual", awareness, ^uintptr(3)) == 0 {
			t.Fatal("real HWND is not PMv2")
		}
		if win("IsWindowVisible", w.hwnd) == 0 || windowText(w.hwnd) != "AetherHub · 等待授权" {
			t.Fatal("expected a visible native pairing HWND")
		}
		work, err := w.workArea()
		if err != nil {
			t.Fatal(err)
		}
		desktop := win("OpenInputDesktop", 0, 0, 1)
		var stationName [64]uint16
		var needed uint32
		win("GetUserObjectInformationW", win("GetProcessWindowStation"), 2, uintptr(unsafe.Pointer(&stationName[0])),
			unsafe.Sizeof(stationName), uintptr(unsafe.Pointer(&needed)))
		if desktop != 0 {
			win("CloseDesktop", desktop)
		}
		t.Logf("current monitor: real HWND=%#x DPI=%d PMv2, work=%dx%d, client=%dx%d, station=%s inputDesktop=%t monitors=%d",
			w.hwnd, realDPI, work.width(), work.height(), w.layout.frame.width(), w.layout.frame.height(),
			syscall.UTF16ToString(stationName[:]), desktop != 0, win("GetSystemMetrics", 80)) // SM_CMONITORS
		t.Logf("GDI fonts: heading=%s code=%s", nativeFont(w.fonts.head), nativeFont(w.fonts.code))
		capture(w, "native-current-dpi.png")
		for id, label := range map[controlID]string{
			idPrimary: "复制配对码并打开网页", idSecondary: "取消配对", idClose: "关闭", idMinimize: "最小化",
			idCode: testPairing().Code, idTimer: "等待网页授权",
		} {
			if got := windowText(w.controls[id]); got != label {
				t.Errorf("control HWND %d name %q, want %q", id, got, label)
			}
		}
		w.focusNext(0, false)
		if focus := win("GetFocus"); focus != 0 {
			if focus != w.controls[idPrimary] {
				t.Fatalf("initial focus HWND = %#x", focus)
			}
			for _, next := range []controlID{idSecondary, idMinimize, idClose, idPrimary} {
				w.keyMessage(message{window: win("GetFocus"), id: wmKeyDown, wParam: 9})
				if win("GetFocus") != w.controls[next] {
					t.Fatalf("Tab did not focus %d", next)
				}
			}
			w.focusNext(w.controls[idPrimary], true)
			if win("GetFocus") != w.controls[idClose] {
				t.Fatal("reverse Tab order")
			}
			t.Log("Win32 focus: primary → cancel → minimize → close → primary; reverse wraps")
		} else {
			t.Log("input focus unavailable on this desktop; direct HWND key messages still tested")
		}
		w.focusNext(0, false)

		// Inject WM_DPICHANGED into our actual HWND. The OS monitor DPI stays fixed.
		// A synthetic work area removes dependence on the current monitor size.
		simulated := box(work.left, work.top, 1800, 1400)
		w.workOverride = &simulated
		for _, dpi := range []int32{96, 120, 144, 192} {
			bounds := box(simulated.left+18, simulated.top+20, scale(baseWidth, dpi), scale(baseHeight, dpi))
			injectDPI(w, dpi, bounds)
			var placed rect
			win("GetWindowRect", w.hwnd, uintptr(unsafe.Pointer(&placed)))
			if placed != bounds || w.dpi != dpi || w.fonts.dpi != dpi ||
				w.layout.header.height() != scale(44, dpi) || w.layout.codeSize != 36 || w.layout.maxScroll() != 0 {
				t.Fatalf("injected %d dpi, HWND rect %+v layout %+v", dpi, placed, w.layout)
			}
			img := capture(w, fmt.Sprintf("injected-%d-percent.png", dpi*100/96))
			if !w.colors.highContrast {
				assertButtonPixels(t, img, w.layout.primary, dpi)
			}
			t.Logf("injected %d%%: HWND client %dx%d, title=%dpx, code=%dpx, OS DPI=%d",
				dpi*100/96, img.Bounds().Dx(), img.Bounds().Dy(), w.layout.header.height(),
				scale(w.fonts.codeSize, dpi), win("GetDpiForWindow", w.hwnd))
		}

		simulated = box(work.left, work.top, 1366, 696)
		injectDPI(w, 144, box(simulated.left, simulated.top-30, 630, 900))
		if w.layout.frame.height() != 696 || w.layout.maxScroll() != 0 {
			t.Fatalf("150%% small work area layout %+v", w.layout)
		}
		capture(w, "injected-150-small-work-area.png")
		injectDPI(w, 144, box(simulated.left, simulated.top, 435, 696))
		if w.layout.maxScroll() != 0 {
			t.Fatal("narrow/tall layout must fit the full viewport")
		}
		capture(w, "injected-150-narrow-tall.png")
		injectDPI(w, 144, box(simulated.left, simulated.top, 435, 518))
		if w.layout.maxScroll() <= 0 {
			t.Fatal("short window must expose scrolling")
		}
		capture(w, "injected-150-narrow-top.png")
		w.keyMessage(message{window: w.hwnd, id: wmKeyDown, wParam: 0x22})
		if w.scroll != w.layout.maxScroll() || w.layout.primary.bottom > w.layout.frame.bottom {
			t.Fatal("Page Down scrolls the viewport and leaves actions inside the client area")
		}
		capture(w, "injected-150-narrow-scrolled.png")
		t.Logf("injected 150%% compact work area 1366x696 and short client 435x518; viewport scroll=%dpx", w.scroll)
		w.scrollTo(0)
		injectDPI(w, 96, box(simulated.left, simulated.top, 420, 600))

		now = w.model.ExpiresAt.Add(-51 * time.Second)
		w.refresh()
		if windowText(w.controls[idTimer]) != "配对码有效期不足一分钟" {
			t.Fatal("urgent accessibility status")
		}
		img := capture(w, "injected-100-urgent.png")
		if !w.colors.highContrast && img.RGBAAt(int(w.layout.meter.left+8), int(w.layout.viewport.top+w.layout.meter.top+1)) != toRGBA(w.colors.warn) {
			t.Fatal("urgent meter must use amber")
		}
		now = w.model.ExpiresAt
		// The user clicked the previous frame's copy button at the deadline.
		win("SendMessageW", w.hwnd, wmCommand, uintptr(idPrimary), w.controls[idPrimary])
		if len(actions) != 0 || windowText(w.controls[idPrimary]) != "获取新配对码" {
			t.Fatal("expired copy must not dispatch or silently become a new request")
		}
		capture(w, "injected-100-expired.png")
		win("SendMessageW", w.hwnd, wmCommand, uintptr(idPrimary), w.controls[idPrimary])
		if len(actions) != 1 || actions[0] != (Action{Kind: RequestNew}) {
			t.Fatalf("expired request action %+v", actions)
		}
		w.model = testPairing()
		now = testTime
		w.model.Phase, w.model.CanRetry = NetworkError, true
		w.refresh()
		capture(w, "injected-100-network-error.png")
		if windowText(w.controls[idPrimary]) != "重试" || win("IsWindowEnabled", w.controls[idPrimary]) == 0 {
			t.Fatal("recoverable network error must offer retry")
		}
		win("SendMessageW", w.hwnd, wmCommand, uintptr(idPrimary), w.controls[idPrimary])
		if len(actions) != 2 || actions[1] != (Action{Kind: Retry}) {
			t.Fatalf("network retry action %+v", actions)
		}
		w.model.Phase, w.model.CanRetry = NetworkError, false
		w.refresh()
		if win("IsWindowEnabled", w.controls[idPrimary]) != 0 {
			t.Fatal("unconfirmed network error must disable retry")
		}
		capture(w, "injected-100-network-unconfirmed.png")
		w.model.Phase = Cancelling
		w.refresh()
		if win("IsWindowEnabled", w.controls[idPrimary]) != 0 || win("IsWindowEnabled", w.controls[idSecondary]) != 0 {
			t.Fatal("both pairing actions must be disabled during cancellation")
		}
		capture(w, "injected-100-cancelling.png")

		w.model = testPairing()
		w.refresh()
		w.focusNext(0, false)
		normalPalette := w.colors
		w.colors = contrastPalette(0, 0xffffff, 0xc0c0c0, 0xffff00, 0)
		contrast := capture(w, "injected-100-high-contrast.png")
		at := w.layout.primary
		if contrast.RGBAAt(int(at.left+scale(20, w.dpi)), int((at.top+at.bottom)/2)) != toRGBA(w.colors.accent) {
			t.Fatal("high-contrast primary button must use the supplied system highlight color")
		}
		w.colors = normalPalette
		win("PostMessageW", w.controls[idPrimary], wmKeyDown, 13, 0) // Enter through the actual pump.
		win("PostMessageW", w.hwnd, wmKeyDown, 27, 0)                // Escape through the actual pump.
		win("PostMessageW", w.hwnd, wmKeyDown, 27, 0)                // Duplicate while cancelling.
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(actions) != 4 || actions[2] != (Action{Kind: CopyAndOpen, Code: testPairing().Code}) || actions[3] != (Action{Kind: Cancel}) {
		t.Fatalf("keyboard actions %+v", actions)
	}
	t.Log("Native HWND controls verified: Enter copy, Escape cancel, expired refresh, network retry and in-flight cancellation guard")
}

func injectDPI(w *window, dpi int32, suggested rect) {
	value := uintptr(dpi) | uintptr(dpi)<<16
	win("SendMessageW", w.hwnd, wmDPIChanged, value, uintptr(unsafe.Pointer(&suggested)))
}

func nativeFont(font uintptr) string {
	dc := win("CreateCompatibleDC", 0)
	defer win("DeleteDC", dc)
	var face [64]uint16
	old := win("SelectObject", dc, font)
	defer win("SelectObject", dc, old)
	win("GetTextFaceW", dc, uintptr(len(face)), uintptr(unsafe.Pointer(&face[0])))
	return syscall.UTF16ToString(face[:])
}

func nativeImage(w *window) (*image.RGBA, error) {
	width, height := w.layout.frame.width(), w.layout.frame.height()
	buffer := newSurface(0, width, height)
	if buffer == nil {
		return nil, fmt.Errorf("create client-only Win32 DIB")
	}
	defer buffer.close()
	if win("SendMessageW", w.hwnd, wmPrintClient, buffer.dc, 4) != 1 {
		return nil, fmt.Errorf("WM_PRINTCLIENT did not render window %#x", w.hwnd)
	}
	win("GdiFlush")
	img := image.NewRGBA(image.Rect(0, 0, int(width), int(height)))
	bits := unsafe.Slice((*byte)(buffer.pixels), len(img.Pix))
	for i := 0; i < len(bits); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = bits[i+2], bits[i+1], bits[i], 255
	}
	return img, nil
}

func saveNativeImage(filename string, img image.Image) error {
	dir := filepath.Join(".aether", "evidence")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	file, err := os.Create(filepath.Join(dir, filename))
	if err != nil {
		return err
	}
	if err := png.Encode(file, img); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

func toRGBA(c color) imagecolor.RGBA {
	return imagecolor.RGBA{R: uint8(c >> 16), G: uint8(c >> 8), B: uint8(c), A: 255}
}

func assertButtonPixels(t *testing.T, img *image.RGBA, bounds rect, dpi int32) {
	t.Helper()
	face := inset(bounds, scale(5, dpi))
	// Inspect an empty patch at the rounded upper-left corner.
	accent, solid, edge := toRGBA(brandPalette().accent), false, false
	for y := face.top; y < face.top+scale(12, dpi); y++ {
		for x := face.left; x < face.left+scale(12, dpi); x++ {
			actual := img.RGBAAt(int(x), int(y))
			solid = solid || actual == accent
			edge = edge || (actual.R > 40 && actual.R < accent.R && actual.G > actual.R)
		}
	}
	if !solid || !edge {
		t.Fatalf("rounded accent button at %d DPI: fill=%t blended edge=%t", dpi, solid, edge)
	}
}
