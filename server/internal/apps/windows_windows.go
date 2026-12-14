// Package apps finds, starts and places the windows of single programs for streaming them on their own virtual
// monitor (see docs/appstream.md).
package apps

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"winstream/server/internal/display"
	"winstream/server/internal/winmgmt"
)

var (
	user32                 = syscall.NewLazyDLL("user32.dll")
	kernel32               = syscall.NewLazyDLL("kernel32.dll")
	procEnumWindows        = user32.NewProc("EnumWindows")
	procGetWindow          = user32.NewProc("GetWindow")
	procGetWindowText      = user32.NewProc("GetWindowTextW")
	procGetWindowThreadPID = user32.NewProc("GetWindowThreadProcessId")
	procGetWindowRect      = user32.NewProc("GetWindowRect")
	procSetWindowPos       = user32.NewProc("SetWindowPos")
	procShowWindow         = user32.NewProc("ShowWindow")
	procIsWindow           = user32.NewProc("IsWindow")
	procIsIconic           = user32.NewProc("IsIconic")
	procIsZoomed           = user32.NewProc("IsZoomed")
	procSetForeground      = user32.NewProc("SetForegroundWindow")
	procGetForeground      = user32.NewProc("GetForegroundWindow")
	procSendInput          = user32.NewProc("SendInput")
	procMonitorFromRect    = user32.NewProc("MonitorFromRect")
	procGetMonitorInfo     = user32.NewProc("GetMonitorInfoW")
	procMonitorFromPoint   = user32.NewProc("MonitorFromPoint")
	procOpenProcess        = kernel32.NewProc("OpenProcess")
	procCloseHandle        = kernel32.NewProc("CloseHandle")
	procQueryImageName     = kernel32.NewProc("QueryFullProcessImageNameW")
)

// Window is a top-level program window.
type Window struct {
	HWND  uintptr `json:"id"`
	PID   uint32  `json:"pid"`
	Title string  `json:"title"`
	Exe   string  `json:"exe"` // full path of the program, "" if it cannot be read
}

// One callback for the process: Windows limits their number.
var (
	enumMu   sync.Mutex
	enumList []uintptr
	enumCB   = syscall.NewCallback(func(h, _ uintptr) uintptr {
		enumList = append(enumList, h)
		return 1
	})
)

func topLevel() []uintptr {
	enumMu.Lock()
	defer enumMu.Unlock()
	enumList = nil
	procEnumWindows.Call(enumCB, 0)
	return enumList
}

// Windows lists the program windows that can be streamed: visible, with a title, not owned by another window.
func Windows() []Window {
	var list []Window
	for _, h := range topLevel() {
		if owner, _, _ := procGetWindow.Call(h, 4); owner != 0 { // GW_OWNER: dialogs belong to their program
			continue
		}
		if !winmgmt.Eligible(h) {
			continue
		}
		list = append(list, describe(h))
	}
	return list
}

func describe(h uintptr) Window {
	w := Window{HWND: h, Title: title(h)}
	procGetWindowThreadPID.Call(h, uintptr(unsafe.Pointer(&w.PID)))
	w.Exe = exePath(w.PID)
	return w
}

func title(h uintptr) string {
	var b [512]uint16
	procGetWindowText.Call(h, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)))
	return syscall.UTF16ToString(b[:])
}

func exePath(pid uint32) string {
	p, _, _ := procOpenProcess.Call(0x1000, 0, uintptr(pid)) // PROCESS_QUERY_LIMITED_INFORMATION
	if p == 0 {
		return ""
	}
	defer procCloseHandle.Call(p)
	var b [1024]uint16
	n := uint32(len(b))
	if r, _, _ := procQueryImageName.Call(p, 0, uintptr(unsafe.Pointer(&b[0])), uintptr(unsafe.Pointer(&n))); r == 0 {
		return ""
	}
	return syscall.UTF16ToString(b[:n])
}

// Alive reports whether the window still exists.
func Alive(h uintptr) bool {
	r, _, _ := procIsWindow.Call(h)
	return r != 0
}

// Launch starts a program and returns its new window. Programs whose window belongs to another process (Explorer
// windows, browsers that are already running, Store apps) are found by comparing the window list with the one
// before the start.
func Launch(ctx context.Context, path string, args []string, dir string) (Window, error) {
	before := map[uintptr]bool{}
	for _, w := range Windows() {
		before[w.HWND] = true
	}
	cmd := exec.Command(path, args...)
	cmd.Dir = dir
	if err := cmd.Start(); err != nil {
		return Window{}, err
	}
	pid := uint32(cmd.Process.Pid)
	ended := make(chan struct{})
	go func() { // the program keeps running on its own
		cmd.Wait()
		close(ended)
	}()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for {
		var fresh []Window
		for _, w := range Windows() {
			if w.PID == pid {
				return w, nil
			}
			if !before[w.HWND] {
				fresh = append(fresh, w)
			}
		}
		// A new window of another process counts once the started process has ended (control.exe hands over to
		// Explorer and exits); while it runs, it may still open its own window.
		if len(fresh) > 0 && closed(ended) {
			return fresh[0], nil
		}
		select {
		case <-ctx.Done():
			if len(fresh) > 0 {
				return fresh[0], nil
			}
			return Window{}, fmt.Errorf("%s opened no window", filepath.Base(path))
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func closed(c chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

// WorkArea returns the part of the monitor without the taskbar.
func WorkArea(mon display.Rect) display.Rect {
	m, _, _ := procMonitorFromRect.Call(uintptr(unsafe.Pointer(&mon)), 0) // MONITOR_DEFAULTTONULL
	if m == 0 {
		return mon
	}
	var mi struct {
		Size      uint32
		Mon, Work display.Rect
		Flags     uint32
	}
	mi.Size = uint32(unsafe.Sizeof(mi))
	if r, _, _ := procGetMonitorInfo.Call(m, uintptr(unsafe.Pointer(&mi))); r == 0 {
		return mon
	}
	return mi.Work
}

const (
	swShowNormal = 1
	swMaximize   = 3
	swpNoZOrder  = 0x0004
	swpNoActive  = 0x0010
)

// Place puts the window maximized onto the monitor. A maximized window does not change the monitor, so it is
// restored and moved first.
func Place(h uintptr, mon display.Rect) error {
	if !Alive(h) {
		return errors.New("the window does not exist any more")
	}
	work := WorkArea(mon)
	if r := rect(h); zoomed(h) && inside(r, mon) && fits(r, work) {
		return nil
	}
	procShowWindow.Call(h, swShowNormal)
	w, ht := min(work.W(), 1024), min(work.H(), 768)
	procSetWindowPos.Call(h, 0, uintptr(work.Left+(work.W()-w)/2), uintptr(work.Top+(work.H()-ht)/2), uintptr(w), uintptr(ht), swpNoZOrder|swpNoActive)
	procShowWindow.Call(h, swMaximize)
	if !inside(rect(h), mon) {
		return errors.New("the window could not be moved")
	}
	return nil
}

// Release moves the window back onto the target monitor in normal size, for example when its stream ends.
func Release(h uintptr, target display.Rect) {
	if !Alive(h) {
		return
	}
	work := WorkArea(target)
	procShowWindow.Call(h, swShowNormal)
	r := rect(h)
	w, ht := min(r.W(), work.W()), min(r.H(), work.H())
	procSetWindowPos.Call(h, 0, uintptr(work.Left+(work.W()-w)/2), uintptr(work.Top+(work.H()-ht)/2), uintptr(w), uintptr(ht), swpNoZOrder|swpNoActive)
}

// Strays moves the other windows of the program (dialogs, second windows) that opened outside its monitor onto it.
// Returns how many were moved.
func Strays(pid uint32, mon display.Rect) int {
	n := 0
	for _, h := range topLevel() {
		var p uint32
		procGetWindowThreadPID.Call(h, uintptr(unsafe.Pointer(&p)))
		if p != pid || !winmgmt.Eligible(h) {
			continue
		}
		r := rect(h)
		if inside(r, mon) {
			continue
		}
		work := WorkArea(mon)
		if iconic, _, _ := procIsIconic.Call(h); iconic != 0 {
			continue
		}
		if zoomed(h) {
			procShowWindow.Call(h, swShowNormal)
			r = rect(h)
		}
		w, ht := min(r.W(), work.W()), min(r.H(), work.H())
		procSetWindowPos.Call(h, 0, uintptr(work.Left+(work.W()-w)/2), uintptr(work.Top+(work.H()-ht)/2), uintptr(w), uintptr(ht), swpNoZOrder|swpNoActive)
		n++
	}
	return n
}

// Front brings the window to the front. Windows only allows that to the process that received the last input,
// so a short Alt press comes first (it opens no menu: down and up without another key).
func Front(h uintptr) error {
	if fg, _, _ := procGetForeground.Call(); fg == h {
		return nil
	}
	if iconic, _, _ := procIsIconic.Call(h); iconic != 0 {
		procShowWindow.Call(h, 9) // SW_RESTORE
	}
	type keyInput struct {
		Type  uint32
		_     uint32
		VK    uint16
		Scan  uint16
		Flags uint32
		Time  uint32
		Extra uintptr
		_     [8]byte
	}
	in := [2]keyInput{{Type: 1, VK: 0x12}, {Type: 1, VK: 0x12, Flags: 2}} // INPUT_KEYBOARD, VK_MENU, KEYEVENTF_KEYUP
	procSendInput.Call(2, uintptr(unsafe.Pointer(&in[0])), unsafe.Sizeof(in[0]))
	procSetForeground.Call(h)
	if fg, _, _ := procGetForeground.Call(); fg != h {
		return errors.New("Windows did not bring the window to the front")
	}
	return nil
}

func rect(h uintptr) display.Rect {
	var r display.Rect
	procGetWindowRect.Call(h, uintptr(unsafe.Pointer(&r)))
	return r
}

func zoomed(h uintptr) bool {
	r, _, _ := procIsZoomed.Call(h)
	return r != 0
}

// fits reports whether a maximized window r fills the work area (its frame hangs over by a few pixels) and was not
// left at the size of an earlier monitor.
func fits(r, work display.Rect) bool {
	dw, dh := r.W()-work.W(), r.H()-work.H()
	return dw >= 0 && dw <= 32 && dh >= 0 && dh <= 32
}

// inside reports whether the centre of r lies on mon.
func inside(r, mon display.Rect) bool {
	cx, cy := (r.Left+r.Right)/2, (r.Top+r.Bottom)/2
	return cx >= mon.Left && cx < mon.Right && cy >= mon.Top && cy < mon.Bottom
}

// Lookup describes h if it is a program window that can be streamed.
func Lookup(h uintptr) (Window, bool) {
	if !Alive(h) || !winmgmt.Eligible(h) {
		return Window{}, false
	}
	if owner, _, _ := procGetWindow.Call(h, 4); owner != 0 {
		return Window{}, false
	}
	return describe(h), true
}

// Running returns the open windows of the program path (a name like notepad.exe is looked up in PATH).
func Running(path string) []Window {
	full, err := exec.LookPath(path)
	if err != nil {
		return nil
	}
	if full, err = filepath.Abs(full); err != nil {
		return nil
	}
	var list []Window
	for _, w := range Windows() {
		if strings.EqualFold(w.Exe, full) {
			list = append(list, w)
		}
	}
	return list
}

// PrimaryRect returns the primary monitor (the one at 0,0).
func PrimaryRect() display.Rect {
	m, _, _ := procMonitorFromPoint.Call(0, 1) // POINT{0,0}, MONITOR_DEFAULTTOPRIMARY
	var mi struct {
		Size      uint32
		Mon, Work display.Rect
		Flags     uint32
	}
	mi.Size = uint32(unsafe.Sizeof(mi))
	procGetMonitorInfo.Call(m, uintptr(unsafe.Pointer(&mi)))
	return mi.Mon
}

// Rect returns the position of the window on the desktop.
func Rect(h uintptr) display.Rect { return rect(h) }

// Inside reports whether the centre of r lies on mon.
func Inside(r, mon display.Rect) bool { return inside(r, mon) }
