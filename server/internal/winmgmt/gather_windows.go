// Package winmgmt moves windows between monitors.
package winmgmt

import (
	"sync"
	"syscall"
	"unsafe"

	"winstream/server/internal/display"
)

var (
	user32                  = syscall.NewLazyDLL("user32.dll")
	dwmapi                  = syscall.NewLazyDLL("dwmapi.dll")
	procEnumWindows         = user32.NewProc("EnumWindows")
	procIsWindowVisible     = user32.NewProc("IsWindowVisible")
	procGetWindowTextLength = user32.NewProc("GetWindowTextLengthW")
	procGetClassName        = user32.NewProc("GetClassNameW")
	procGetWindowLong       = user32.NewProc("GetWindowLongPtrW")
	procGetWindowPlacement  = user32.NewProc("GetWindowPlacement")
	procGetWindowRect       = user32.NewProc("GetWindowRect")
	procIsHungAppWindow     = user32.NewProc("IsHungAppWindow")
	procSetWindowPlacement  = user32.NewProc("SetWindowPlacement")
	procDwmGetWindowAttr    = dwmapi.NewProc("DwmGetWindowAttribute")
)

type point struct{ X, Y int32 }

// WINDOWPLACEMENT (44 bytes)
type windowPlacement struct {
	Length    uint32
	Flags     uint32
	ShowCmd   uint32
	MinPos    point
	MaxPos    point
	NormalPos display.Rect
}

// Shell windows that must never be moved.
var skipClasses = map[string]bool{
	"Progman": true, "WorkerW": true, "Shell_TrayWnd": true, "Shell_SecondaryTrayWnd": true,
}

const (
	gwlExStyle     = ^uintptr(19) // GWL_EXSTYLE = -20
	wsExToolWindow = 0x00000080
	dwmwaCloaked   = 14
	swMinimized    = 2 // SW_SHOWMINIMIZED
	swMaximized    = 3
	swShowNoActive = 4 // normal size, without taking the focus
)

// A single callback for the whole process (Windows limits the number of callbacks).
var (
	mu       sync.Mutex
	curTgt   display.Rect
	curMoved int
	curKeep  []display.Rect // windows on these monitors stay (programs streamed on their own monitor)
	enumCB   = syscall.NewCallback(enumProc)
)

// Gather moves all normal windows whose centre lies outside target to this monitor.
// The size is kept (at most shrunk to the monitor), maximized windows stay maximized.
// Windows on the monitors in keep are left where they are. Returns the number of moved windows.
func Gather(target display.Rect, keep ...display.Rect) int {
	mu.Lock()
	defer mu.Unlock()
	curTgt, curKeep, curMoved = target, keep, 0
	procEnumWindows.Call(enumCB, 0)
	return curMoved
}

func enumProc(h syscall.Handle, _ uintptr) uintptr {
	if !eligible(h) {
		return 1
	}
	wp := windowPlacement{}
	wp.Length = uint32(unsafe.Sizeof(wp))
	if r, _, _ := procGetWindowPlacement.Call(uintptr(h), uintptr(unsafe.Pointer(&wp))); r == 0 {
		return 1
	}
	t, n := curTgt, wp.NormalPos
	// What counts is where the window really is: for maximized windows NormalPos (the place after restoring) can
	// lie on another monitor. Only minimized ones have no real place.
	pos := n
	if wp.ShowCmd != swMinimized {
		procGetWindowRect.Call(uintptr(h), uintptr(unsafe.Pointer(&pos)))
	}
	if centerIn(pos, t) {
		return 1
	}
	for _, k := range curKeep {
		if centerIn(pos, k) {
			return 1
		}
	}
	if !centerIn(n, t) {
		w, hgt := min(n.W(), t.W()), min(n.H(), t.H())
		left, top := t.Left+(t.W()-w)/2, t.Top+(t.H()-hgt)/2
		wp.NormalPos = display.Rect{Left: left, Top: top, Right: left + w, Bottom: top + hgt}
	}
	wp.Flags = 0
	if wp.ShowCmd == swMaximized {
		// A maximized window does not change the monitor: first restore and move it, then maximize it.
		wp.ShowCmd = swShowNoActive
		procSetWindowPlacement.Call(uintptr(h), uintptr(unsafe.Pointer(&wp)))
		wp.ShowCmd = swMaximized
	}
	if r, _, _ := procSetWindowPlacement.Call(uintptr(h), uintptr(unsafe.Pointer(&wp))); r != 0 {
		curMoved++
	}
	return 1
}

func centerIn(r, t display.Rect) bool {
	cx, cy := (r.Left+r.Right)/2, (r.Top+r.Bottom)/2
	return cx >= t.Left && cx < t.Right && cy >= t.Top && cy < t.Bottom
}

func eligible(h syscall.Handle) bool {
	if v, _, _ := procIsWindowVisible.Call(uintptr(h)); v == 0 {
		return false
	}
	if hung, _, _ := procIsHungAppWindow.Call(uintptr(h)); hung != 0 {
		return false // a program that hangs would block the gathering
	}
	if n, _, _ := procGetWindowTextLength.Call(uintptr(h)); n == 0 {
		return false
	}
	if ex, _, _ := procGetWindowLong.Call(uintptr(h), gwlExStyle); ex&wsExToolWindow != 0 {
		return false
	}
	var cloaked uint32
	procDwmGetWindowAttr.Call(uintptr(h), dwmwaCloaked, uintptr(unsafe.Pointer(&cloaked)), 4)
	if cloaked != 0 { // for example apps on other virtual desktops
		return false
	}
	buf := make([]uint16, 64)
	procGetClassName.Call(uintptr(h), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return !skipClasses[syscall.UTF16ToString(buf)]
}

// Eligible reports whether h is a normal program window: visible, with a title, not a tool window, not cloaked,
// not part of the shell, not hanging.
func Eligible(h uintptr) bool { return eligible(syscall.Handle(h)) }
