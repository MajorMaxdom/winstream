// Package health judges whether winstream can stream the desktop right now.
package health

import "winstream/server/internal/desk"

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
	// Detached: the session is not at the console; desk.TakeBack brings it back. Abandoned: nobody uses it over RDP
	// either, so the next regular user gets it back without asking.
	Detached  bool `json:"detached,omitempty"`
	Abandoned bool `json:"abandoned,omitempty"`
}

// Check looks at session, GPU and stream; the first problem counts.
func Check(gpu func() error, stalled func() bool) Report {
	if !desk.Attached() {
		return Report{Session, "The Windows session is not attached to the console (RDP connected?)", true, desk.Abandoned()}
	}
	if desk.InputDesktop() != "Default" {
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
