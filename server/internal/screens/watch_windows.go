package screens

import (
	"context"
	"encoding/json"
	"time"

	"winstream/server/internal/display"
)

// Im Modus "auto" folgt winstream den physischen Monitoren auch im laufenden Betrieb: eingeschaltet → diese
// streamen, alle aus → virtuelle. Beim Umschalten werden alle Clients getrennt; sie verbinden sich nach 0,5 s
// von selbst neu, und der erste entscheidet den Modus frisch (beginLocked).
const (
	watchInterval = 5 * time.Second
	watchConfirm  = time.Second // zweite Abfrage: Ein einzelner DDC/CI-Fehler soll nicht umschalten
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
			names := make([]string, len(outs)) // virtuelle Monitore können kein DDC/CI und zählen nie als an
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

// reset beendet die laufende Sitzung sofort und trennt ihre Clients.
func (m *Manager) reset(changed chan struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.changed != changed || m.mode == "" {
		return // inzwischen läuft eine andere Sitzung
	}
	m.log.Info("physische Monitore ein- oder ausgeschaltet, Modus wird neu bestimmt", "bisher", m.mode)
	close(m.changed)
	for _, s := range m.slots { // zuerst alle: Der Abbau eines Bildschirms startet sonst die Encoder der anderen neu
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

// SetMonitors schaltet alle physischen Monitore ein oder aus und wechselt danach den Modus.
// Läuft im Hintergrund: Ein Monitor braucht nach dem Einschalten etwa 4 s, bis er antwortet.
func (m *Manager) SetMonitors(on bool) {
	m.mu.Lock()
	names, changed, mode := append([]string(nil), m.physical...), m.changed, m.mode
	m.mu.Unlock()
	if m.cfg.Screens.Mode != "auto" || mode == "" || len(names) == 0 || !m.powering.CompareAndSwap(false, true) {
		return
	}
	m.log.Info("physische Monitore schalten", "an", on, "namen", names)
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
		m.log.Warn("Monitore reagieren nicht auf den Schaltbefehl", "an", on)
		m.broadcastInfo()
	}()
}

// broadcastInfo meldet allen Clients den unveränderten Zustand (der Button im Browser wartet darauf).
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
