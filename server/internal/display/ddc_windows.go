package display

import (
	"sync"
	"syscall"
	"unsafe"
)

// Betriebszustand physischer Monitore über DDC/CI (VCP-Code 0xD6, Power Mode: 1 = an).
// Windows meldet nur, ob ein Kabel steckt; ob der Monitor eingeschaltet ist, weiß nur der Monitor selbst.
// Ein ausgeschalteter Monitor antwortet nicht – genauso wie einer, bei dem DDC/CI im Menü abgeschaltet ist.

var (
	modDXVA2                       = syscall.NewLazyDLL("dxva2.dll")
	procEnumDisplayMonitors        = user32.NewProc("EnumDisplayMonitors")
	procGetMonitorInfo             = user32.NewProc("GetMonitorInfoW")
	procGetNumberOfPhysicalMonitor = modDXVA2.NewProc("GetNumberOfPhysicalMonitorsFromHMONITOR")
	procGetPhysicalMonitors        = modDXVA2.NewProc("GetPhysicalMonitorsFromHMONITOR")
	procGetVCPFeature              = modDXVA2.NewProc("GetVCPFeatureAndVCPFeatureReply")
	procSetVCPFeature              = modDXVA2.NewProc("SetVCPFeature")
	procDestroyPhysicalMonitors    = modDXVA2.NewProc("DestroyPhysicalMonitors")
)

type monitorInfoEx struct {
	Size    uint32
	Monitor Rect
	Work    Rect
	Flags   uint32
	Device  [32]uint16
}

type physicalMonitor struct {
	Handle syscall.Handle
	Desc   [128]uint16
}

// Ein Callback für den ganzen Prozess (Windows begrenzt die Zahl der Callbacks).
var (
	monMu   sync.Mutex
	monList map[string]uintptr
	monCB   = syscall.NewCallback(func(hm, _, _, _ uintptr) uintptr {
		mi := monitorInfoEx{}
		mi.Size = uint32(unsafe.Sizeof(mi))
		if r, _, _ := procGetMonitorInfo.Call(hm, uintptr(unsafe.Pointer(&mi))); r != 0 {
			monList[syscall.UTF16ToString(mi.Device[:])] = hm
		}
		return 1
	})
)

const vcpPower = 0xD6 // 1 = an, 4 = Standby, 5 = aus

var ddcMu sync.Mutex // DDC/CI ist langsam (~60 ms) und verträgt keine gleichzeitigen Zugriffe

// PoweredOn fragt für jeden genannten Monitor (\\.\DISPLAYn) per DDC/CI ab, ob er eingeschaltet ist.
// false heißt: aus, im Standby oder DDC/CI nicht verfügbar.
func PoweredOn(names []string) map[string]bool {
	res := map[string]bool{}
	eachPhysical(names, func(name string, h uintptr) {
		var typ, cur, max uint32
		r, _, _ := procGetVCPFeature.Call(h, vcpPower,
			uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&cur)), uintptr(unsafe.Pointer(&max)))
		if r != 0 && cur == 1 {
			res[name] = true
		}
	})
	return res
}

// SetPower schaltet Monitore ein oder ganz aus. Nicht Standby: Dort meldet der Lenovo T24d-10 weiter "an".
func SetPower(names []string, on bool) {
	v := uintptr(5)
	if on {
		v = 1
	}
	eachPhysical(names, func(_ string, h uintptr) { procSetVCPFeature.Call(h, vcpPower, v) })
}

func eachPhysical(names []string, fn func(name string, h uintptr)) {
	ddcMu.Lock()
	defer ddcMu.Unlock()
	monMu.Lock()
	monList = map[string]uintptr{}
	procEnumDisplayMonitors.Call(0, 0, monCB, 0)
	hmons := monList
	monMu.Unlock()

	for _, name := range names {
		hm, ok := hmons[name]
		if !ok {
			continue
		}
		var n uint32
		if r, _, _ := procGetNumberOfPhysicalMonitor.Call(hm, uintptr(unsafe.Pointer(&n))); r == 0 || n == 0 {
			continue
		}
		pms := make([]physicalMonitor, n)
		if r, _, _ := procGetPhysicalMonitors.Call(hm, uintptr(n), uintptr(unsafe.Pointer(&pms[0]))); r == 0 {
			continue
		}
		for _, pm := range pms {
			fn(name, uintptr(pm.Handle))
		}
		procDestroyPhysicalMonitors.Call(uintptr(n), uintptr(unsafe.Pointer(&pms[0])))
	}
}
