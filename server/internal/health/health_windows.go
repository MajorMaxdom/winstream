// Package health judges whether winstream can stream the desktop right now.
package health

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
	// Detached: the session belongs to RDP (connected or closed); TakeConsole brings it back.
	Detached bool `json:"detached,omitempty"`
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
	if _, at := session(); !at {
		return Report{Session, "The Windows session is not attached to the console (RDP connected?)", true}
	}
	if inputDesktop() != "Default" {
		return Report{Status: Session, Text: "Windows is locked or shows a UAC dialog"}
	}
	if err := gpu(); err != nil {
		return Report{Status: GPU, Text: "No usable graphics card found"}
	}
	if stalled() {
		return Report{Status: Stream, Text: "The encoder delivers no pictures"}
	}
	return Report{Status: OK}
}

// session returns the own session and whether it is attached to the console.
func session() (id uint32, console bool) {
	procProcessIdToSession.Call(uintptr(os.Getpid()), uintptr(unsafe.Pointer(&id)))
	c, _, _ := procConsoleSession.Call()
	return id, uint32(c) == id
}

// TakeConsole attaches the own session to the console again, like scripts/to-console.cmd. It ends an RDP connection.
func TakeConsole() error {
	id, at := session()
	if at {
		return nil
	}
	c := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "tscon.exe"), fmt.Sprint(id), "/dest:console")
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	if out, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("tscon: %w %s", err, strings.TrimSpace(string(out)))
	}
	return nil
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
