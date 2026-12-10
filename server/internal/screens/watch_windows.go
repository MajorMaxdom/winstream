package screens

import (
	"context"
	"encoding/json"
	"time"

	"winstream/server/internal/display"
)

// In mode "auto" winstream follows the physical monitors during operation too: switched on → stream these,
// all off → virtual ones. All clients are disconnected for the change; they reconnect by themselves after 0.5 s,
// and the first one decides the mode again (beginLocked).
const (
	watchInterval = 5 * time.Second
	watchConfirm  = time.Second // second query: a single DDC/CI error must not cause a change
)

func (m *Manager) startWatchLocked() {
	if m.cfg.Screens.Mode != "auto" {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.watchStop = cancel
	mode, changed := m.mode, m.changed
	go func() {
		differs := func() bool {
			a, err := display.ResolveAdapter(m.cfg.Capture.Adapter)
			if err != nil {
				return false
			}
			outs, err := display.Outputs(a)
			if err != nil {
				return false
			}
			names := make([]string, len(outs)) // virtual monitors have no DDC/CI and never count as switched on
			for i, o := range outs {
				names[i] = o.Name
			}
			return (len(display.PoweredOn(names)) > 0) != (mode == ModePhysical)
		}
		wait := func(d time.Duration) bool {
			select {
			case <-ctx.Done():
				return false
			case <-time.After(d):
				return true
			}
		}
		for wait(watchInterval) {
			if differs() && wait(watchConfirm) && differs() {
				m.reset(changed)
				return
			}
		}
	}()
}

// reset ends the current session at once and disconnects its clients.
func (m *Manager) reset(changed chan struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.changed != changed || m.mode == "" {
		return // another session is running by now
	}
	m.log.Info("physical monitors switched on or off, deciding the mode again", "before", m.mode)
	close(m.changed)
	for _, s := range m.slots { // all of them first: removing one screen would otherwise restart the encoders of the others
		s.hub.Drop()
	}
	for _, s := range m.slots {
		s.refs = 0
		if s.teardown != nil {
			s.teardown.Stop()
			s.teardown = nil
		}
		m.teardownLocked(s)
	}
	m.endIfIdleLocked()
}

// SetMonitors switches all physical monitors on or off and changes the mode afterwards.
// Runs in the background: after switching on, a monitor takes about 4 s until it answers.
func (m *Manager) SetMonitors(on bool) {
	m.mu.Lock()
	names, changed, mode := append([]string(nil), m.physical...), m.changed, m.mode
	m.mu.Unlock()
	if m.cfg.Screens.Mode != "auto" || mode == "" || len(names) == 0 || !m.powering.CompareAndSwap(false, true) {
		return
	}
	m.log.Info("switching physical monitors", "on", on, "names", names)
	go func() {
		defer m.powering.Store(false)
		for range 3 {
			display.SetPower(names, on)
			for range 4 {
				time.Sleep(1500 * time.Millisecond)
				n := len(display.PoweredOn(names))
				if on && n == len(names) || !on && n == 0 {
					if on != (mode == ModePhysical) {
						m.reset(changed)
					} else {
						m.broadcastInfo()
					}
					return
				}
			}
		}
		m.log.Warn("monitors do not react to the power command", "on", on)
		m.broadcastInfo()
	}()
}

// broadcastInfo sends the unchanged state to all clients (the button in the browser is waiting for it).
func (m *Manager) broadcastInfo() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.mode == "" {
		return
	}
	for _, s := range m.slots {
		if s.refs > 0 {
			b, _ := json.Marshal(m.infoLocked(s))
			s.hub.SendText(b)
		}
	}
}
