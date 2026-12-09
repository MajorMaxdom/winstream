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

// PoweredOn fragt für jeden genannten Monitor (\\.\DISPLAYn) per DDC/CI ab, ob er eingeschaltet ist.
// false heißt: aus, im Standby oder DDC/CI nicht verfügbar.
func PoweredOn(names []string) map[string]bool {
	monMu.Lock()
	monList = map[string]uintptr{}
	procEnumDisplayMonitors.Call(0, 0, monCB, 0)
	hmons := monList
	monMu.Unlock()

	res := map[string]bool{}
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
			var typ, cur, max uint32
			r, _, _ := procGetVCPFeature.Call(uintptr(pm.Handle), 0xD6,
				uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&cur)), uintptr(unsafe.Pointer(&max)))
			if r != 0 && cur == 1 {
				res[name] = true
			}
		}
		procDestroyPhysicalMonitors.Call(uintptr(n), uintptr(unsafe.Pointer(&pms[0])))
	}
	return res
}
