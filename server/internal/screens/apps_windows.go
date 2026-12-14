package screens

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"winstream/server/internal/apps"
	"winstream/server/internal/config"
	"winstream/server/internal/display"
	"winstream/server/internal/stream"
)

// Programs (Appstream, docs/appstream.md) are extra slots after the screens: index screens.max and up. Each gets its
// own virtual monitor in the size of the browser window plus the taskbar; its window is maximized there, and the
// encoder captures only the work area. Everything that takes a screen index (Join, Resize, Detach, Rect, Hold,
// input, pointer) works for them unchanged.

// AppRef names the program a client wants: an entry of cfg.Apps or an open window.
type AppRef struct {
	Config int     // index in cfg.Apps, -1 = Window
	Window uintptr // window handle
}

type appState struct {
	hwnd  uintptr
	pid   uint32
	title string
	ref   int // cfg.Apps index the window was opened for, -1 = an open window
	stop  context.CancelFunc
}

const (
	appPoll         = 500 * time.Millisecond
	taskbarWait     = 1500 * time.Millisecond // a new monitor gets its taskbar a moment after it appears
	taskbarAssume   = 48                      // height at 100 % until it has been measured (Windows 11)
	launchingWindow = 15 * time.Second
)

// AttachApp registers a client for a program: it finds or starts the window, puts it maximized on a monitor of
// the browser's size and returns the slot index, which the client then uses like a screen index.
func (m *Manager) AttachApp(ctx context.Context, ref AppRef, w, h int, dpr float64, zoom int) (idx int, hub *stream.Hub, info Info, changed <-chan struct{}, err error) {
	win, err := m.findWindow(ctx, ref)
	if err != nil {
		return 0, nil, Info{}, nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.mode == "" {
		if err := m.beginLocked(); err != nil {
			return 0, nil, Info{}, nil, err
		}
	}
	var s *slot
	for _, c := range m.slots {
		if c.program && c.app != nil && c.app.hwnd == win.HWND {
			s = c
			break
		}
	}
	if s == nil {
		for _, c := range m.slots {
			if c.program && c.app == nil && c.refs == 0 && c.virt == nil && c.teardown == nil {
				s = c
				break
			}
		}
	}
	if s == nil {
		return 0, nil, Info{}, nil, fmt.Errorf("at most %d programs can be streamed at the same time (app_max)", m.cfg.AppMax)
	}
	if m.dev == nil { // physical mode: the device is only opened for programs
		a, err := display.ResolveAdapter(m.cfg.Capture.Adapter)
		if err == nil {
			err = m.openDeviceLocked(a)
		}
		if err != nil {
			m.endIfIdleLocked()
			return 0, nil, Info{}, nil, fmt.Errorf("virtual monitor for the program: %w", err)
		}
	}
	fresh := s.app == nil
	if fresh {
		s.app = &appState{hwnd: win.HWND, pid: win.PID, title: win.Title, ref: ref.Config}
	}
	if err := m.ensureVirtualLocked(s, w, h, dpr, zoom); err != nil {
		if fresh && s.refs == 0 {
			m.releaseAppLocked(s)
			if s.virt != nil {
				m.removeVirtualLocked(s)
			}
		}
		m.endIfIdleLocked()
		return 0, nil, Info{}, nil, err
	}
	if !fresh { // the same size: the monitor stays, but the window may have been moved meanwhile
		m.placeAppLocked(s)
	}
	if err := apps.Front(win.HWND); err != nil {
		m.log.Info("program not in front", "program", s.app.title, "err", err)
	}
	if s.app.stop == nil {
		m.startAppPollLocked(s)
	}
	s.refs++
	if s.teardown != nil {
		s.teardown.Stop()
		s.teardown = nil
	}
	m.log.Info("program streamed", "slot", s.idx, "title", s.app.title, "pid", s.app.pid)
	return s.idx, s.hub, m.infoLocked(s), m.changed, nil
}

// findWindow returns the window for ref: an open window, a window of the configured program that is not streamed
// yet, or the window of a newly started one. Runs without the lock: starting a program takes up to 15 s.
func (m *Manager) findWindow(ctx context.Context, ref AppRef) (apps.Window, error) {
	if ref.Config < 0 {
		if w, ok := apps.Lookup(ref.Window); ok {
			return w, nil
		}
		return apps.Window{}, errors.New("the window does not exist any more")
	}
	if ref.Config >= len(m.cfg.Apps) {
		return apps.Window{}, errors.New("unknown program")
	}
	a := m.cfg.Apps[ref.Config]
	m.mu.Lock()
	used := map[uintptr]bool{}
	var mine uintptr
	for _, s := range m.slots {
		if s.program && s.app != nil {
			used[s.app.hwnd] = true
			if s.app.ref == ref.Config && apps.Alive(s.app.hwnd) {
				mine = s.app.hwnd
			}
		}
	}
	m.mu.Unlock()
	if mine != 0 { // somebody streams it already: watch the same one
		if w, ok := apps.Lookup(mine); ok {
			return w, nil
		}
	}
	for _, w := range apps.Running(a.Path) {
		if !used[w.HWND] {
			return w, nil
		}
	}
	ctx, cancel := context.WithTimeout(ctx, launchingWindow)
	defer cancel()
	w, err := apps.Launch(ctx, a.Path, a.Args, a.Dir)
	if err != nil {
		return apps.Window{}, fmt.Errorf("start %s: %w", a.Name, err)
	}
	m.log.Info("program started", "name", a.Name, "title", w.Title, "pid", w.PID)
	return w, nil
}

// targetFor is target plus the taskbar for program monitors: the work area then has the size of the browser.
func (m *Manager) targetFor(s *slot, cssW, cssH int, dpr float64, zoom int) (w, h, pct int) {
	w, h, pct = m.target(cssW, cssH, dpr, zoom)
	if s.program && m.taskbar >= 0 {
		tb := m.taskbar
		if tb == 0 {
			tb = taskbarAssume
		}
		h = min(h+(tb*pct/100+1)&^1, 2160)
	}
	return w, h, pct
}

// monitorRectLocked returns the whole monitor of a slot.
func (m *Manager) monitorRectLocked(s *slot) (display.Rect, error) {
	a, out, _, err := m.output(s.idx)
	if err != nil {
		return display.Rect{}, err
	}
	return display.OutputRect(a, out)
}

// placeAppLocked maximizes the program on its monitor and sets the capture region to the work area.
func (m *Manager) placeAppLocked(s *slot) {
	if s.app == nil || s.name == "" {
		return
	}
	mon, err := m.monitorRectLocked(s)
	if err != nil {
		m.log.Warn("program monitor", "slot", s.idx, "err", err)
		return
	}
	if err := apps.Place(s.app.hwnd, mon); err != nil {
		m.log.Warn("place program", "title", s.app.title, "err", err)
	}
	work := apps.WorkArea(mon)
	if m.taskbar >= 0 && work == mon { // wait for the taskbar, so the picture does not change size right away
		for t := time.Now(); time.Since(t) < taskbarWait && work == mon; time.Sleep(50 * time.Millisecond) {
			work = apps.WorkArea(mon)
		}
		if work == mon {
			m.taskbar = -1 // no taskbar on other monitors (Windows setting): do not wait again
			m.log.Info("no taskbar on program monitors")
		}
	}
	if work != mon && s.scale > 0 {
		m.taskbar = int(mon.H()-work.H()) * 100 / s.scale
	}
	m.setRegion(s, mon, work)
}

func (m *Manager) setRegion(s *slot, mon, work display.Rect) {
	g := config.Region{X: int(work.Left - mon.Left), Y: int(work.Top - mon.Top), W: int(work.W()), H: int(work.H())}
	if g.W <= 0 || g.H <= 0 || g.X < 0 || g.Y < 0 {
		g = config.Region{}
	}
	s.target.Store(&capTarget{name: s.name, virtual: true, region: g})
}

// startAppPollLocked watches the program while it is streamed: windows that open on another monitor are fetched,
// the window is put back when it leaves its monitor, the region follows the taskbar, and the browsers learn when
// the window is closed.
func (m *Manager) startAppPollLocked(s *slot) {
	ctx, cancel := context.WithCancel(context.Background())
	st := s.app
	st.stop = cancel
	go func() {
		t := time.NewTicker(appPoll)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			if !apps.Alive(st.hwnd) {
				m.log.Info("program window closed", "title", st.title)
				b, _ := json.Marshal(map[string]string{"type": "appclosed"})
				s.hub.SendText(b)
				return
			}
			m.mu.Lock()
			if s.app != st || ctx.Err() != nil {
				m.mu.Unlock()
				return
			}
			restart := false
			if mon, err := m.monitorRectLocked(s); err == nil {
				if n := apps.Strays(st.pid, mon); n > 0 {
					m.log.Info("program windows fetched", "title", st.title, "count", n)
				}
				if !apps.Inside(apps.Rect(st.hwnd), mon) {
					_ = apps.Place(st.hwnd, mon)
				}
				work := apps.WorkArea(mon)
				if t := s.target.Load(); t != nil && work != mon {
					g := t.region
					if g.W != int(work.W()) || g.H != int(work.H()) || g.X != int(work.Left-mon.Left) || g.Y != int(work.Top-mon.Top) {
						m.setRegion(s, mon, work)
						restart = true
					}
				}
			}
			m.mu.Unlock()
			if restart { // the taskbar came late or changed: capture the new work area
				m.log.Info("program region changed", "slot", s.idx)
				s.hub.Pause()
				s.hub.Resume()
				m.mu.Lock()
				if s.app == st {
					b, _ := json.Marshal(m.infoLocked(s))
					s.hub.SendText(b)
				}
				m.mu.Unlock()
			}
		}
	}()
}

// releaseAppLocked ends the stream of a program: the window goes back to the primary monitor in normal size and
// keeps running.
func (m *Manager) releaseAppLocked(s *slot) {
	st := s.app
	if st == nil {
		return
	}
	if st.stop != nil {
		st.stop()
	}
	s.app = nil
	if apps.Alive(st.hwnd) {
		apps.Release(st.hwnd, apps.PrimaryRect())
		m.log.Info("program back on the primary monitor", "title", st.title)
	}
}

// programRects returns the monitors of the programs that are streamed (Gather leaves their windows there).
func (m *Manager) programRects() []display.Rect {
	var list []display.Rect
	for _, s := range m.slots {
		if !s.program || s.target.Load() == nil {
			continue
		}
		if a, out, _, err := m.output(s.idx); err == nil {
			if r, err := display.OutputRect(a, out); err == nil {
				list = append(list, r)
			}
		}
	}
	return list
}

// Program is an entry of the start page.
type Program struct {
	ID       int    `json:"id"` // index in cfg.Apps
	Name     string `json:"name"`
	Path     string `json:"path"`
	Streamed bool   `json:"streamed"` // somebody watches it right now
}

// OpenWindow is a program window that is open right now.
type OpenWindow struct {
	ID       string `json:"id"` // window handle as a decimal number
	Title    string `json:"title"`
	Exe      string `json:"exe"`
	Streamed bool   `json:"streamed"`
}

// Programs lists the configured programs and the open windows for the start page.
func (m *Manager) Programs() (list []Program, open []OpenWindow) {
	m.mu.Lock()
	streamed, refs := map[uintptr]bool{}, map[int]bool{}
	for _, s := range m.slots {
		if s.program && s.app != nil && s.refs > 0 {
			streamed[s.app.hwnd] = true
			refs[s.app.ref] = true
		}
	}
	m.mu.Unlock()
	list = []Program{}
	for i, a := range m.cfg.Apps {
		list = append(list, Program{ID: i, Name: a.Name, Path: a.Path, Streamed: refs[i]})
	}
	open = []OpenWindow{}
	for _, w := range apps.Windows() {
		open = append(open, OpenWindow{ID: fmt.Sprint(w.HWND), Title: w.Title, Exe: w.Exe, Streamed: streamed[w.HWND]})
	}
	return list, open
}

// Focus brings the program of slot idx to the front (the browser tab became visible): keys go to it then.
func (m *Manager) Focus(idx int) {
	m.mu.Lock()
	var h uintptr
	if idx >= 0 && idx < len(m.slots) && m.slots[idx].program && m.slots[idx].app != nil {
		h = m.slots[idx].app.hwnd
	}
	m.mu.Unlock()
	if h != 0 {
		_ = apps.Front(h)
	}
}
