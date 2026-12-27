package desktopui

import (
	"strconv"
	"sync/atomic"
	"syscall"
	"unsafe"
)

const (
	wmGetObject        = 0x003d
	uiaRootObjectID    = -25
	uiaInvokePatternID = 10000
	uiaLiveRegionEvent = 20024
	uiaUnavailable     = 0x80040201
	uiaDisabled        = 0x80040200
	eNoInterface       = 0x80004002
	eOutOfMemory       = 0x8007000e
)

var (
	iidUnknown   = syscall.GUID{Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidRaw       = syscall.GUID{Data1: 0xd6dd68d1, Data2: 0x86fd, Data3: 0x4332, Data4: [8]byte{0x86, 0x66, 0x9a, 0xbe, 0xde, 0xa2, 0xd2, 0x4c}}
	iidInvoke    = syscall.GUID{Data1: 0x54fcb24b, Data2: 0xe18e, Data3: 0x47a2, Data4: [8]byte{0xb4, 0xd3, 0xec, 0xcb, 0xe7, 0x75, 0x99, 0xa2}}
	rawVTable    [7]uintptr
	invokeVTable [4]uintptr
)

// The two COM interfaces occupy consecutive vtable pointers. The HWND and
// COM clients own independent references. Storage is allocated by COM.
type uiaElement struct {
	raw, invoke uintptr
	refs        atomic.Int32
	hwnd        atomic.Uintptr
	id          controlID
}

type variant struct {
	tag     uint16
	padding [3]uint16
	value   uintptr
	extra   uintptr // The Win64 VARIANT union also fits a pair of pointers.
}

func initAccessibility() {
	rawVTable = [7]uintptr{
		syscall.NewCallback(uiaQuery), syscall.NewCallback(uiaAddRef), syscall.NewCallback(uiaRelease),
		syscall.NewCallback(uiaOptions), syscall.NewCallback(uiaPattern),
		syscall.NewCallback(uiaProperty), syscall.NewCallback(uiaHost),
	}
	invokeVTable = [4]uintptr{
		syscall.NewCallback(func(p *uintptr, iid *syscall.GUID, out *unsafe.Pointer) uintptr {
			return uiaQuery(invokeOwner(p), iid, out)
		}),
		syscall.NewCallback(func(p *uintptr) uintptr { return uiaAddRef(invokeOwner(p)) }),
		syscall.NewCallback(func(p *uintptr) uintptr { return uiaRelease(invokeOwner(p)) }),
		syscall.NewCallback(uiaInvoke),
	}
}

func newUIAElement(hwnd uintptr, id controlID) *uiaElement {
	addr := win("CoTaskMemAlloc", unsafe.Sizeof(uiaElement{}))
	if addr == 0 {
		return nil
	}
	p := (*uiaElement)(*(*unsafe.Pointer)(unsafe.Pointer(&addr)))
	*p = uiaElement{
		raw: uintptr(unsafe.Pointer(&rawVTable[0])), invoke: uintptr(unsafe.Pointer(&invokeVTable[0])), id: id,
	}
	p.hwnd.Store(hwnd)
	p.refs.Store(1)
	return p
}

func invokeOwner(p *uintptr) *uiaElement {
	return (*uiaElement)(unsafe.Add(unsafe.Pointer(p), -int(unsafe.Offsetof(uiaElement{}.invoke))))
}

func uiaQuery(p *uiaElement, iid *syscall.GUID, out *unsafe.Pointer) uintptr {
	switch *iid {
	case iidUnknown, iidRaw:
		*out = unsafe.Pointer(p)
	case iidInvoke:
		if p.id <= idClose {
			*out = unsafe.Pointer(&p.invoke)
			break
		}
		fallthrough
	default:
		*out = nil
		return eNoInterface
	}
	uiaAddRef(p)
	return 0
}

func uiaAddRef(p *uiaElement) uintptr { return uintptr(p.refs.Add(1)) }

func uiaRelease(p *uiaElement) uintptr {
	left := p.refs.Add(-1)
	if left == 0 {
		win("CoTaskMemFree", uintptr(unsafe.Pointer(p)))
	}
	return uintptr(left)
}

func (p *uiaElement) disconnect() {
	p.hwnd.Store(0)
	win("UiaDisconnectProvider", uintptr(unsafe.Pointer(p)))
	uiaRelease(p)
}

func uiaOptions(_ *uiaElement, out *uint32) uintptr {
	*out = 2 // ProviderOptions_ServerSideProvider
	return 0
}

func uiaPattern(p *uiaElement, id int32, out *unsafe.Pointer) uintptr {
	*out = nil
	if p.id <= idClose && id == uiaInvokePatternID {
		*out = unsafe.Pointer(&p.invoke)
		uiaAddRef(p)
	}
	return 0
}

func uiaHost(p *uiaElement, out *unsafe.Pointer) uintptr {
	hwnd := p.hwnd.Load()
	if hwnd == 0 {
		*out = nil
		return uiaUnavailable
	}
	return win("UiaHostProviderFromHwnd", hwnd, uintptr(unsafe.Pointer(out)))
}

func uiaProperty(p *uiaElement, key int32, out *variant) uintptr {
	*out = variant{}
	hwnd := p.hwnd.Load()
	if hwnd == 0 {
		return uiaUnavailable
	}
	button := p.id <= idClose
	switch key {
	case 30003: // ControlType
		out.tag, out.value = 3, 50020 // VT_I4, Text
		if button {
			out.value = 50000 // Button
		}
	case 30005, 30011: // Name or AutomationId
		value := strconv.Itoa(int(p.id))
		if key == 30005 {
			value = windowText(hwnd)
		}
		bstr := win("SysAllocString", uintptr(unsafe.Pointer(wide(value))))
		if bstr == 0 {
			return eOutOfMemory
		}
		out.tag, out.value = 8, bstr // VT_BSTR
	case 30009, 30010, 30016, 30017: // IsKeyboardFocusable, IsEnabled, IsControlElement, IsContentElement
		enabled := win("IsWindowEnabled", hwnd) != 0
		out.tag = 11 // VT_BOOL
		if key == 30016 || key == 30017 || (enabled && (key == 30010 || button)) {
			out.value = 0xffff // VARIANT_TRUE
		}
	case 30135: // LiveSetting
		if p.id == idTimer {
			out.tag, out.value = 3, 1 // Polite
		}
	}
	return 0
}

func uiaInvoke(iface *uintptr) uintptr {
	p := invokeOwner(iface)
	hwnd := p.hwnd.Load()
	if hwnd == 0 {
		return uiaUnavailable
	}
	if win("IsWindowEnabled", hwnd) == 0 {
		return uiaDisabled
	}
	parent := win("GetParent", hwnd)
	// Queue the same guarded action as a native push button click.
	if parent == 0 || win("PostMessageW", parent, wmCommand, uintptr(p.id), hwnd) == 0 {
		return uiaUnavailable
	}
	return 0
}
