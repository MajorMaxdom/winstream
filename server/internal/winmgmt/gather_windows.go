// Package winmgmt verschiebt Fenster zwischen Monitoren.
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

// WINDOWPLACEMENT (44 Bytes)
type windowPlacement struct {
	Length    uint32
	Flags     uint32
	ShowCmd   uint32
	MinPos    point
	MaxPos    point
	NormalPos display.Rect
}

// Shell-Fenster, die nie verschoben werden dürfen.
var skipClasses = map[string]bool{
	"Progman": true, "WorkerW": true, "Shell_TrayWnd": true, "Shell_SecondaryTrayWnd": true,
}

const (
	gwlExStyle     = ^uintptr(19) // GWL_EXSTYLE = -20
	wsExToolWindow = 0x00000080
	dwmwaCloaked   = 14
	swMinimized    = 2 // SW_SHOWMINIMIZED
	swMaximized    = 3
	swShowNoActive = 4 // normale Größe, ohne den Fokus zu nehmen
)

// Ein einziger Callback für den ganzen Prozess (Windows begrenzt die Zahl der Callbacks).
var (
	mu       sync.Mutex
	curTgt   display.Rect
	curMoved int
	enumCB   = syscall.NewCallback(enumProc)
)

// Gather holt alle normalen Fenster, deren Mittelpunkt außerhalb von target liegt, auf diesen Monitor.
// Die Größe bleibt erhalten (höchstens auf den Monitor verkleinert), maximierte Fenster bleiben maximiert.
// Liefert die Zahl der verschobenen Fenster.
func Gather(target display.Rect) int {
	mu.Lock()
	defer mu.Unlock()
	curTgt, curMoved = target, 0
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
	// Es zählt, wo das Fenster wirklich ist: Bei maximierten Fenstern kann NormalPos (die Lage nach dem
	// Verkleinern) auf einem anderen Monitor liegen. Nur minimierte haben keine echte Lage.
	pos := n
	if wp.ShowCmd != swMinimized {
		procGetWindowRect.Call(uintptr(h), uintptr(unsafe.Pointer(&pos)))
	}
	if centerIn(pos, t) {
		return 1
	}
	if !centerIn(n, t) {
		w, hgt := min(n.W(), t.W()), min(n.H(), t.H())
		left, top := t.Left+(t.W()-w)/2, t.Top+(t.H()-hgt)/2
		wp.NormalPos = display.Rect{Left: left, Top: top, Right: left + w, Bottom: top + hgt}
	}
	wp.Flags = 0
	if wp.ShowCmd == swMaximized {
		// Ein maximiertes Fenster wechselt den Monitor nicht: erst verkleinern und verschieben, dann maximieren.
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
		return false // ein hängendes Programm würde das Holen blockieren
	}
	if n, _, _ := procGetWindowTextLength.Call(uintptr(h)); n == 0 {
		return false
	}
	if ex, _, _ := procGetWindowLong.Call(uintptr(h), gwlExStyle); ex&wsExToolWindow != 0 {
		return false
	}
	var cloaked uint32
	procDwmGetWindowAttr.Call(uintptr(h), dwmwaCloaked, uintptr(unsafe.Pointer(&cloaked)), 4)
	if cloaked != 0 { // z. B. Apps auf anderen virtuellen Desktops
		return false
	}
	buf := make([]uint16, 64)
	procGetClassName.Call(uintptr(h), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return !skipClasses[syscall.UTF16ToString(buf)]
}
