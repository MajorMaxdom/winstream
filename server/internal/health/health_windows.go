// Package health beurteilt, ob winstream den Desktop gerade streamen kann.
package health

import (
	"os"
	"syscall"
	"unsafe"
)

// Zustände, wie sie /healthz meldet. Der Aufpasser startet nur bei Stream neu (oder wenn gar keine Antwort
// kommt): Gegen eine Sitzung in RDP oder eine fehlende GPU hilft kein Neustart.
const (
	OK      = "ok"
	Session = "session" // Sitzung nicht an der Konsole, gesperrt oder UAC-Dialog offen
	GPU     = "gpu"
	Stream  = "stream" // ein Browser wartet, aber es kommen keine Bilder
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

// Check prüft Sitzung, GPU und Stream; das erste Problem zählt.
func Check(gpu func() error, stalled func() bool) Report {
	var own uint32
	procProcessIdToSession.Call(uintptr(os.Getpid()), uintptr(unsafe.Pointer(&own)))
	if console, _, _ := procConsoleSession.Call(); uint32(console) != own {
		return Report{Session, "Die Windows-Sitzung hängt nicht an der Konsole (RDP verbunden?)"}
	}
	if inputDesktop() != "Default" {
		return Report{Session, "Windows ist gesperrt oder zeigt einen UAC-Dialog"}
	}
	if err := gpu(); err != nil {
		return Report{GPU, "Keine nutzbare Grafikkarte gefunden"}
	}
	if stalled() {
		return Report{Stream, "Der Encoder liefert keine Bilder"}
	}
	return Report{Status: OK}
}

// inputDesktop liefert den Namen des Desktops, der gerade Eingaben bekommt ("Default", "Winlogon"; leer = kein Zugriff).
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
