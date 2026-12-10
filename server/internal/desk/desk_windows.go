// Package desk looks after the place of the Windows session: at the console (the monitors, where winstream can
// capture), in RDP, or abandoned (disconnected from both).
package desk

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	kernel32               = syscall.NewLazyDLL("kernel32.dll")
	user32                 = syscall.NewLazyDLL("user32.dll")
	wtsapi32               = syscall.NewLazyDLL("wtsapi32.dll")
	procProcessIdToSession = kernel32.NewProc("ProcessIdToSessionId")
	procConsoleSession     = kernel32.NewProc("WTSGetActiveConsoleSessionId")
	procTickCount          = kernel32.NewProc("GetTickCount")
	procLastInput          = user32.NewProc("GetLastInputInfo")
	procOpenInputDesktop   = user32.NewProc("OpenInputDesktop")
	procGetUserObjectInfo  = user32.NewProc("GetUserObjectInformationW")
	procCloseDesktop       = user32.NewProc("CloseDesktop")
	procSessionInfo        = wtsapi32.NewProc("WTSQuerySessionInformationW")
	procFreeMemory         = wtsapi32.NewProc("WTSFreeMemory")
	procDisconnect         = wtsapi32.NewProc("WTSDisconnectSession")
)

const currentSession = 0xFFFFFFFF // WTS_CURRENT_SESSION

func session() (id uint32, console bool) {
	procProcessIdToSession.Call(uintptr(os.Getpid()), uintptr(unsafe.Pointer(&id)))
	c, _, _ := procConsoleSession.Call()
	return id, uint32(c) == id
}

// Attached reports whether the session is at the console.
func Attached() bool {
	_, at := session()
	return at
}

// Abandoned reports whether the session is neither at the console nor used over RDP: RDP was closed, or Leave.
func Abandoned() bool {
	const connectState, disconnected = 8, 4
	var p *uint32
	var n uint32
	r, _, _ := procSessionInfo.Call(0, currentSession, connectState, uintptr(unsafe.Pointer(&p)), uintptr(unsafe.Pointer(&n)))
	if r == 0 || p == nil {
		return false
	}
	defer procFreeMemory.Call(uintptr(unsafe.Pointer(p)))
	return *p == disconnected
}

// LeftAlone reports whether the session is abandoned and stays so for a second. While somebody signs in over RDP it
// looks abandoned for a moment too, and must not be taken away from them.
func LeftAlone() bool {
	for i := range 5 {
		if i > 0 {
			time.Sleep(250 * time.Millisecond)
		}
		if !Abandoned() {
			return false
		}
	}
	return true
}

// WaitReady waits until the desktop can be captured, but not longer than limit: a UAC dialog, the lock screen or RDP
// may be in the way.
func WaitReady(ctx context.Context, limit time.Duration) {
	for t := time.Now(); time.Since(t) < limit && ctx.Err() == nil; time.Sleep(100 * time.Millisecond) {
		if Attached() && InputDesktop() == "Default" {
			return
		}
	}
}

// InputDesktop returns the name of the desktop that receives input right now ("Default", "Winlogon"; empty = no access).
func InputDesktop() string {
	h, _, _ := procOpenInputDesktop.Call(0, 0, 1) // DESKTOP_READOBJECTS
	if h == 0 {
		return ""
	}
	defer procCloseDesktop.Call(h)
	var buf [64]uint16
	var n uint32
	if r, _, _ := procGetUserObjectInfo.Call(h, 2, uintptr(unsafe.Pointer(&buf[0])), unsafe.Sizeof(buf), uintptr(unsafe.Pointer(&n))); r == 0 { // UOI_NAME
		return ""
	}
	return syscall.UTF16ToString(buf[:])
}

var takeMu sync.Mutex

// TakeBack attaches the session to the console again, like scripts/to-console.cmd, and waits until the desktop is
// there. It needs no Windows password and ends an RDP connection.
func TakeBack() error {
	takeMu.Lock()
	defer takeMu.Unlock()
	id, at := session()
	if at {
		return nil
	}
	c := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "tscon.exe"), fmt.Sprint(id), "/dest:console")
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	if out, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("tscon: %w %s", err, strings.TrimSpace(string(out)))
	}
	for range 100 {
		if Attached() && InputDesktop() == "Default" {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return errors.New("the desktop does not appear")
}

// Leave disconnects the session from the console: the monitors show the Windows sign-in, programs keep running.
// Unlike the lock screen, winstream can undo this with TakeBack.
func Leave() error {
	if r, _, err := procDisconnect.Call(0, currentSession, 0); r == 0 {
		return fmt.Errorf("WTSDisconnectSession: %w", err)
	}
	return nil
}

// idle is the time since the last key or mouse movement in this session.
func idle() time.Duration {
	in := struct{ size, tick uint32 }{size: 8}
	if r, _, _ := procLastInput.Call(uintptr(unsafe.Pointer(&in))); r == 0 {
		return 0
	}
	now, _, _ := procTickCount.Call()
	return time.Duration(uint32(now)-in.tick) * time.Millisecond // also right when the counter wraps around
}
