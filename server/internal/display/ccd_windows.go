package display

import (
	"fmt"
	"syscall"
	"unsafe"
)

// CCD API (QueryDisplayConfig/SetDisplayConfig), the way the Windows display settings go.
// ChangeDisplaySettingsEx fails in this VM (Proxmox adapter + P620) with DISP_CHANGE_FAILED.

var (
	procGetDisplayConfigBufferSizes = user32.NewProc("GetDisplayConfigBufferSizes")
	procQueryDisplayConfig          = user32.NewProc("QueryDisplayConfig")
	procSetDisplayConfig            = user32.NewProc("SetDisplayConfig")
	procDisplayConfigGetDeviceInfo  = user32.NewProc("DisplayConfigGetDeviceInfo")
)

// DISPLAYCONFIG_PATH_INFO (72 bytes) and DISPLAYCONFIG_MODE_INFO (64 bytes) as uint32 fields:
// Path: [0,1] source adapter LUID, [2] source ID, [3] source mode index, [5,6] target adapter LUID, [7] target ID.
// Mode: [0] type (1 = source), [1] ID, [4] width, [5] height, [7] X, [8] Y.
type ccdPath [18]uint32
type ccdMode [16]uint32

const (
	qdcOnlyActivePaths    = 2
	errInsufficientBuffer = 122
	sdcApply              = 0x80
	sdcUseSuppliedConfig  = 0x20
	sdcSaveToDatabase     = 0x200
	sdcAllowChanges       = 0x400
	modeTypeSource        = 1
)

func queryActive() ([]ccdPath, []ccdMode, error) {
	for range 5 {
		var np, nm uint32
		if r, _, _ := procGetDisplayConfigBufferSizes.Call(qdcOnlyActivePaths, uintptr(unsafe.Pointer(&np)), uintptr(unsafe.Pointer(&nm))); r != 0 {
			return nil, nil, fmt.Errorf("GetDisplayConfigBufferSizes: %d", r)
		}
		paths := make([]ccdPath, np+1)
		modes := make([]ccdMode, nm+1)
		r, _, _ := procQueryDisplayConfig.Call(qdcOnlyActivePaths, uintptr(unsafe.Pointer(&np)), uintptr(unsafe.Pointer(&paths[0])),
			uintptr(unsafe.Pointer(&nm)), uintptr(unsafe.Pointer(&modes[0])), 0)
		if r == errInsufficientBuffer { // the layout has changed between the calls
			continue
		}
		if r != 0 {
			return nil, nil, fmt.Errorf("QueryDisplayConfig: %d", r)
		}
		return paths[:np], modes[:nm], nil
	}
	return nil, nil, fmt.Errorf("QueryDisplayConfig: the layout keeps changing")
}

type sourceDeviceName struct {
	Type, Size uint32
	LUIDLow    uint32
	LUIDHigh   uint32
	ID         uint32
	Name       [32]uint16
}

func sourceName(luidLow, luidHigh, id uint32) (string, error) {
	d := sourceDeviceName{Type: 1, LUIDLow: luidLow, LUIDHigh: luidHigh, ID: id} // 1 = GET_SOURCE_NAME
	d.Size = uint32(unsafe.Sizeof(d))
	if r, _, _ := procDisplayConfigGetDeviceInfo.Call(uintptr(unsafe.Pointer(&d))); r != 0 {
		return "", fmt.Errorf("DisplayConfigGetDeviceInfo: %d", r)
	}
	return syscall.UTF16ToString(d.Name[:]), nil
}

// TargetSourceName returns the GDI name (\\.\DISPLAYn) of the monitor at the target (adapter LUID + target ID),
// for example for a virtual monitor that was just created. "" = not active (yet).
func TargetSourceName(luidLow uint32, luidHigh int32, targetID uint32) (string, error) {
	paths, _, err := queryActive()
	if err != nil {
		return "", err
	}
	for _, p := range paths {
		if p[5] == luidLow && int32(p[6]) == luidHigh && p[7] == targetID {
			return sourceName(p[0], p[1], p[2])
		}
	}
	return "", nil
}

// SetPrimary makes the monitor name the primary screen (position 0,0) and moves all others by the same amount, so
// the layout stays the same. With save Windows remembers the layout. Do not use that for virtual monitors:
// Windows restores them together with an old resolution.
func SetPrimary(name string, save bool) error {
	paths, modes, err := queryActive()
	if err != nil {
		return err
	}
	idx := -1
	for _, p := range paths {
		if n, err := sourceName(p[0], p[1], p[2]); err == nil && n == name && int(p[3]) < len(modes) {
			idx = int(p[3])
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("monitor %s not active", name)
	}
	dx, dy := int32(modes[idx][7]), int32(modes[idx][8])
	if dx == 0 && dy == 0 {
		return nil
	}
	for i := range modes {
		if modes[i][0] == modeTypeSource {
			modes[i][7] = uint32(int32(modes[i][7]) - dx)
			modes[i][8] = uint32(int32(modes[i][8]) - dy)
		}
	}
	flags := uintptr(sdcApply | sdcUseSuppliedConfig | sdcAllowChanges)
	if save {
		flags |= sdcSaveToDatabase
	}
	r, _, _ := procSetDisplayConfig.Call(uintptr(len(paths)), uintptr(unsafe.Pointer(&paths[0])),
		uintptr(len(modes)), uintptr(unsafe.Pointer(&modes[0])), flags)
	if r != 0 {
		return fmt.Errorf("SetDisplayConfig: %d", r)
	}
	return nil
}

// SetSize sets the resolution of the monitor name (without storing it in Windows).
func SetSize(name string, w, h int) error {
	paths, modes, err := queryActive()
	if err != nil {
		return err
	}
	for i, p := range paths {
		n, err := sourceName(p[0], p[1], p[2])
		if err != nil || n != name || int(p[3]) >= len(modes) {
			continue
		}
		modes[p[3]][4], modes[p[3]][5] = uint32(w), uint32(h)
		paths[i][8] = 0xffffffff // target mode open: Windows picks the right one
		r, _, _ := procSetDisplayConfig.Call(uintptr(len(paths)), uintptr(unsafe.Pointer(&paths[0])),
			uintptr(len(modes)), uintptr(unsafe.Pointer(&modes[0])), sdcApply|sdcUseSuppliedConfig|sdcAllowChanges)
		if r != 0 {
			return fmt.Errorf("SetDisplayConfig: %d", r)
		}
		return nil
	}
	return fmt.Errorf("monitor %s not active", name)
}

// FindOutput looks up a monitor of the adapter by its GDI name.
func FindOutput(adapter int, name string) (Output, error) {
	outs, err := Outputs(adapter)
	if err != nil {
		return Output{}, err
	}
	for _, o := range outs {
		if o.Name == name {
			return o, nil
		}
	}
	return Output{}, fmt.Errorf("monitor %s not on adapter %d", name, adapter)
}

var procDisplayConfigSetDeviceInfo = user32.NewProc("DisplayConfigSetDeviceInfo")

// Scaling steps of the Windows display settings. The (undocumented) DPI API counts in steps relative to the
// recommended step of the monitor.
var dpiSteps = []int{100, 125, 150, 175, 200, 225, 250, 300, 350, 400, 450, 500}

type dpiScaleGet struct {
	Type     int32 // -3 = DISPLAYCONFIG_DEVICE_INFO_GET_DPI_SCALE
	Size     uint32
	LUIDLow  uint32
	LUIDHigh uint32
	ID       uint32
	Min      int32
	Cur      int32
	Max      int32
}

type dpiScaleSet struct {
	Type     int32 // -4 = DISPLAYCONFIG_DEVICE_INFO_SET_DPI_SCALE
	Size     uint32
	LUIDLow  uint32
	LUIDHigh uint32
	ID       uint32
	Rel      int32
}

func sourceOf(name string) (luidLow, luidHigh, id uint32, err error) {
	paths, _, err := queryActive()
	if err != nil {
		return 0, 0, 0, err
	}
	for _, p := range paths {
		if n, err := sourceName(p[0], p[1], p[2]); err == nil && n == name {
			return p[0], p[1], p[2], nil
		}
	}
	return 0, 0, 0, fmt.Errorf("monitor %s not active", name)
}

// SetScale sets the Windows scaling of the monitor as close to percent as possible (Windows limits the
// maximum depending on the resolution) and returns the step that was set.
func SetScale(name string, percent int) (int, error) {
	lo, hi, id, err := sourceOf(name)
	if err != nil {
		return 0, err
	}
	g := dpiScaleGet{Type: -3, LUIDLow: lo, LUIDHigh: hi, ID: id}
	g.Size = uint32(unsafe.Sizeof(g))
	if r, _, _ := procDisplayConfigGetDeviceInfo.Call(uintptr(unsafe.Pointer(&g))); r != 0 {
		return 0, fmt.Errorf("read DPI: %d", r)
	}
	rec := -int(g.Min) // index of the recommended step
	want := 0
	for i, s := range dpiSteps {
		if abs(s-percent) < abs(dpiSteps[want]-percent) {
			want = i
		}
	}
	rel := max(int(g.Min), min(want-rec, int(g.Max)))
	idx := max(0, min(rec+rel, len(dpiSteps)-1))
	if rel == int(g.Cur) {
		return dpiSteps[idx], nil
	}
	s := dpiScaleSet{Type: -4, LUIDLow: lo, LUIDHigh: hi, ID: id, Rel: int32(rel)}
	s.Size = uint32(unsafe.Sizeof(s))
	if r, _, _ := procDisplayConfigSetDeviceInfo.Call(uintptr(unsafe.Pointer(&s))); r != 0 {
		return 0, fmt.Errorf("set DPI: %d", r)
	}
	return dpiSteps[idx], nil
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
