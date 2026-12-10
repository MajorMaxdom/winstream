package display

import (
	"sync"
	"syscall"
	"unsafe"
)

// Power state of physical monitors over DDC/CI (VCP code 0xD6, power mode: 1 = on).
// Windows only reports whether a cable is plugged in; only the monitor itself knows whether it is switched on.
// A monitor that is switched off does not answer, just like one with DDC/CI disabled in its menu.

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

// One callback for the whole process (Windows limits the number of callbacks).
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

const vcpPower = 0xD6 // 1 = on, 4 = standby, 5 = off

var ddcMu sync.Mutex // DDC/CI is slow (~60 ms) and cannot handle simultaneous access

// PoweredOn asks every named monitor (\\.\DISPLAYn) over DDC/CI whether it is switched on.
// false means: off, in standby or DDC/CI not available.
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

// SetPower switches monitors on or completely off. Not standby: there the Lenovo T24d-10 still reports "on".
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
