// Package display fragt über DXGI die Monitore eines Grafikadapters ab
// (gleiche Adapter-/Output-Nummerierung wie FFmpeg d3d11va und ddagrab).
package display

import (
	"fmt"
	"syscall"
	"unsafe"
)

type Rect struct{ Left, Top, Right, Bottom int32 }

func (r Rect) W() int32 { return r.Right - r.Left }
func (r Rect) H() int32 { return r.Bottom - r.Top }

type Output struct {
	Index    int
	Name     string // z. B. \\.\DISPLAY2
	Rect     Rect   // Position im virtuellen Desktop (physische Pixel)
	Attached bool
	Rotation uint32
}

type guid struct {
	Data1        uint32
	Data2, Data3 uint16
	Data4        [8]byte
}

var (
	iidIDXGIFactory1 = guid{0x770aae78, 0xf26f, 0x4dba, [8]byte{0xa8, 0x29, 0x25, 0x3c, 0x83, 0xd1, 0xb3, 0x87}}

	modDXGI                = syscall.NewLazyDLL("dxgi.dll")
	procCreateDXGIFactory1 = modDXGI.NewProc("CreateDXGIFactory1")
)

// vtable-Indizes
const (
	vtRelease        = 2
	vtEnumAdapters   = 7 // IDXGIFactory
	vtEnumOutputs    = 7 // IDXGIAdapter
	vtAdapterGetDesc = 8 // IDXGIAdapter
	vtOutputGetDesc  = 7 // IDXGIOutput
	errNotFound      = 0x887A0002
)

type adapterDesc struct {
	Description           [128]uint16
	VendorID, DeviceID    uint32
	SubSysID, Revision    uint32
	DedicatedVideoMemory  uintptr
	DedicatedSystemMemory uintptr
	SharedSystemMemory    uintptr
	LUID                  [2]uint32
}

const VendorNVIDIA = 0x10DE

// FindAdapter liefert den DXGI-Index des ersten Adapters eines Herstellers.
// Die Reihenfolge ist nicht fest: Windows zählt ab dem Adapter des Hauptbildschirms. Deshalb bei jedem
// Encoder-Start und jeder Positionsabfrage neu suchen, nicht einmal beim Programmstart.
func FindAdapter(vendor uint32) (int, string, error) {
	var factory unsafe.Pointer
	if hr, _, _ := procCreateDXGIFactory1.Call(uintptr(unsafe.Pointer(&iidIDXGIFactory1)), uintptr(unsafe.Pointer(&factory))); int32(hr) < 0 {
		return 0, "", fmt.Errorf("CreateDXGIFactory1: 0x%08x", uint32(hr))
	}
	defer release(factory)
	for i := 0; ; i++ {
		var ad unsafe.Pointer
		hr := comCall(factory, vtEnumAdapters, uintptr(i), uintptr(unsafe.Pointer(&ad)))
		if uint32(hr) == errNotFound {
			break
		}
		if int32(hr) < 0 {
			return 0, "", fmt.Errorf("EnumAdapters(%d): 0x%08x", i, uint32(hr))
		}
		var d adapterDesc
		hr = comCall(ad, vtAdapterGetDesc, uintptr(unsafe.Pointer(&d)))
		release(ad)
		if int32(hr) >= 0 && d.VendorID == vendor {
			return i, syscall.UTF16ToString(d.Description[:]), nil
		}
	}
	return 0, "", fmt.Errorf("kein Adapter von Hersteller 0x%04x gefunden", vendor)
}

// AdapterLUID liefert die LUID eines Adapters (stabil bis zum Neustart; braucht z. B. SudoVDA als Render-GPU).
func AdapterLUID(adapter int) (low uint32, high int32, err error) {
	var factory unsafe.Pointer
	if hr, _, _ := procCreateDXGIFactory1.Call(uintptr(unsafe.Pointer(&iidIDXGIFactory1)), uintptr(unsafe.Pointer(&factory))); int32(hr) < 0 {
		return 0, 0, fmt.Errorf("CreateDXGIFactory1: 0x%08x", uint32(hr))
	}
	defer release(factory)
	var ad unsafe.Pointer
	if hr := comCall(factory, vtEnumAdapters, uintptr(adapter), uintptr(unsafe.Pointer(&ad))); int32(hr) < 0 {
		return 0, 0, fmt.Errorf("EnumAdapters(%d): 0x%08x", adapter, uint32(hr))
	}
	defer release(ad)
	var d adapterDesc
	if hr := comCall(ad, vtAdapterGetDesc, uintptr(unsafe.Pointer(&d))); int32(hr) < 0 {
		return 0, 0, fmt.Errorf("GetDesc: 0x%08x", uint32(hr))
	}
	return d.LUID[0], int32(d.LUID[1]), nil
}

// ResolveAdapter liefert configured, oder bei -1 den aktuellen Index der NVIDIA-GPU.
func ResolveAdapter(configured int) (int, error) {
	if configured >= 0 {
		return configured, nil
	}
	i, _, err := FindAdapter(VendorNVIDIA)
	return i, err
}

// comCall ruft eine COM-Methode auf. Die Argumente enthalten oft Adressen von Go-Variablen als uintptr. Die
// Direktive hält diese Variablen auf dem Heap: Lägen sie auf dem Stack, könnte er während des Aufrufs umziehen,
// und Windows schriebe das Ergebnis in fremden Speicher (Absturz am 10.12.2026 in FindAdapter).
//
//go:uintptrescapes
func comCall(obj unsafe.Pointer, idx int, args ...uintptr) uintptr {
	vtbl := *(*unsafe.Pointer)(obj)
	fn := *(*uintptr)(unsafe.Add(vtbl, idx*int(unsafe.Sizeof(uintptr(0)))))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{uintptr(obj)}, args...)...)
	return r
}

func release(obj unsafe.Pointer) {
	if obj != nil {
		comCall(obj, vtRelease)
	}
}

type outputDesc struct {
	DeviceName [32]uint16
	Rect       Rect
	Attached   int32
	Rotation   uint32
	Monitor    uintptr
}

// Outputs listet die Monitore des Adapters mit DXGI-Index adapter.
func Outputs(adapter int) ([]Output, error) {
	var factory unsafe.Pointer
	if hr, _, _ := procCreateDXGIFactory1.Call(uintptr(unsafe.Pointer(&iidIDXGIFactory1)), uintptr(unsafe.Pointer(&factory))); int32(hr) < 0 {
		return nil, fmt.Errorf("CreateDXGIFactory1: 0x%08x", uint32(hr))
	}
	defer release(factory)

	var ad unsafe.Pointer
	if hr := comCall(factory, vtEnumAdapters, uintptr(adapter), uintptr(unsafe.Pointer(&ad))); int32(hr) < 0 {
		return nil, fmt.Errorf("EnumAdapters(%d): 0x%08x", adapter, uint32(hr))
	}
	defer release(ad)

	var outs []Output
	for i := 0; ; i++ {
		var out unsafe.Pointer
		hr := comCall(ad, vtEnumOutputs, uintptr(i), uintptr(unsafe.Pointer(&out)))
		if uint32(hr) == errNotFound {
			break
		}
		if int32(hr) < 0 {
			return outs, fmt.Errorf("EnumOutputs(%d): 0x%08x", i, uint32(hr))
		}
		var d outputDesc
		hr = comCall(out, vtOutputGetDesc, uintptr(unsafe.Pointer(&d)))
		release(out)
		if int32(hr) < 0 {
			return outs, fmt.Errorf("GetDesc(%d): 0x%08x", i, uint32(hr))
		}
		outs = append(outs, Output{
			Index: i, Name: syscall.UTF16ToString(d.DeviceName[:]), Rect: d.Rect,
			Attached: d.Attached != 0, Rotation: d.Rotation,
		})
	}
	return outs, nil
}

// OutputRect liefert die Desktop-Koordinaten eines Monitors.
func OutputRect(adapter, output int) (Rect, error) {
	outs, err := Outputs(adapter)
	if err != nil {
		return Rect{}, err
	}
	if output < 0 || output >= len(outs) {
		return Rect{}, fmt.Errorf("Output %d nicht vorhanden (%d Monitore)", output, len(outs))
	}
	return outs[output].Rect, nil
}

var (
	user32                            = syscall.NewLazyDLL("user32.dll")
	procSetProcessDpiAwarenessContext = user32.NewProc("SetProcessDpiAwarenessContext")
	procGetSystemMetrics              = user32.NewProc("GetSystemMetrics")
)

// SetDPIAware schaltet Per-Monitor-DPI-Bewusstsein ein, damit Koordinaten echte Pixel sind.
func SetDPIAware() {
	const perMonitorV2 = ^uintptr(3) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = -4
	procSetProcessDpiAwarenessContext.Call(perMonitorV2)
}

// VirtualScreen liefert das Rechteck des gesamten virtuellen Desktops.
func VirtualScreen() Rect {
	m := func(i uintptr) int32 { r, _, _ := procGetSystemMetrics.Call(i); return int32(r) }
	x, y := m(76), m(77) // SM_XVIRTUALSCREEN, SM_YVIRTUALSCREEN
	return Rect{x, y, x + m(78), y + m(79)}
}
