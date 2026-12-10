// Package health judges whether winstream can stream the desktop right now.
package health

import (
	"os"
	"syscall"
	"unsafe"
)

// States as /healthz reports them. The supervisor only restarts for Stream (or if there is no answer at all):
// against a session in RDP or a missing GPU a restart does not help.
const (
	OK      = "ok"
	Session = "session" // session not at the console, locked, or a UAC dialog is open
	GPU     = "gpu"
	Stream  = "stream" // a browser is waiting, but no pictures arrive
)

type Report struct {
	Status string `json:"status"`
	Text   string `json:"text,omitempty"`
}

var (
	kernel32               = syscall.NewLazyDLL("kernel32.dll")
	user32                 = syscall.NewLazyDLL("user32.dll")
	procProcessIdToSession = kernel32.NewProc("ProcessIdToSessionId")
	procConsoleSession     = kernel32.NewProc("WTSGetActiveConsoleSessionId")
	procOpenInputDesktop   = user32.NewProc("OpenInputDesktop")
	procGetUserObjectInfo  = user32.NewProc("GetUserObjectInformationW")
	procCloseDesktop       = user32.NewProc("CloseDesktop")
)

// Check looks at session, GPU and stream; the first problem counts.
func Check(gpu func() error, stalled func() bool) Report {
	var own uint32
	procProcessIdToSession.Call(uintptr(os.Getpid()), uintptr(unsafe.Pointer(&own)))
	if console, _, _ := procConsoleSession.Call(); uint32(console) != own {
		return Report{Session, "The Windows session is not attached to the console (RDP connected?)"}
	}
	if inputDesktop() != "Default" {
		return Report{Session, "Windows is locked or shows a UAC dialog"}
	}
	if err := gpu(); err != nil {
		return Report{GPU, "No usable graphics card found"}
	}
	if stalled() {
		return Report{Stream, "The encoder delivers no pictures"}
	}
	return Report{Status: OK}
}

// inputDesktop returns the name of the desktop that receives input right now ("Default", "Winlogon"; empty = no access).
func inputDesktop() string {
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
