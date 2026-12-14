// Package screens manages the screens that can be streamed: either the physical monitors of the GPU or
// virtual monitors (SudoVDA) whose resolution follows the browser window. Every screen has its own
// encoder (stream.Hub); every browser window shows exactly one of them.
//
// The mode is decided when the first client arrives and no screen is active: physical monitors
// switched on (DDC/CI) → physical, otherwise virtual. After that watch_windows.go looks out for changes.
package screens

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"winstream/server/internal/capture"
	"winstream/server/internal/config"
	"winstream/server/internal/desk"
	"winstream/server/internal/display"
	"winstream/server/internal/record"
	"winstream/server/internal/secure"
	"winstream/server/internal/stream"
	"winstream/server/internal/vdisplay"
	"winstream/server/internal/winmgmt"
)

const (
	ModePhysical = "physical"
	ModeVirtual  = "virtual"
)

// Info describes a screen for the client.
type Info struct {
	Type  string `json:"type"` // "screen"
	Index int    `json:"index"`
	Count int    `json:"count"` // number of screens available in this mode
	Mode  string `json:"mode"`
	Name  string `json:"name"`
	W     int32  `json:"w"`
	H     int32  `json:"h"`
	Scale int    `json:"scale"`         // Windows scaling in percent (virtual)
	Power bool   `json:"power"`         // physical monitors can be switched on and off (SetMonitors)
	App   string `json:"app,omitempty"` // Type "app": title of the program window
}

// capTarget is the monitor the encoder of a screen captures. It is read without the manager's lock:
// while the layout changes, the manager holds the lock and waits for the encoders to end.
type capTarget struct {
	name    string
	virtual bool
	region  config.Region // programs: only the work area of their monitor (without the taskbar)
}

type slot struct {
	target   atomic.Pointer[capTarget]
	idx      int
	hub      *stream.Hub
	refs     int
	name     string // \\.\DISPLAYn that is being captured
	virt     *vdisplay.Monitor
	w, h     int
	want     int // wanted Windows scaling in percent
	scale    int // applied scaling
	teardown *time.Timer
	measure  int // clients with a running latency measurement
	clock    *winmgmt.Clock
	program  bool      // a slot for a single program (index >= screens.max), see apps_windows.go
	app      *appState // the program shown in a program slot, nil = free
}

type Manager struct {
	log *slog.Logger
	cfg config.Config

	mu          sync.Mutex
	mode        string // "" = nothing active
	physical    []string
	prevPrimary string
	slots       []*slot
	dev         *vdisplay.Device
	pingStop    context.CancelFunc
	watchStop   context.CancelFunc
	changed     chan struct{} // belongs to the current session, closed when the mode changes
	powering    atomic.Bool   // SetMonitors is running
	taskbar     int           // height of the taskbar on program monitors at 100 % (measured), -1 = none there
}

func New(log *slog.Logger, cfg config.Config) *Manager {
	m := &Manager{log: log, cfg: cfg}
	for i := range cfg.Screens.Max + cfg.AppMax {
		s := &slot{idx: i, program: i >= cfg.Screens.Max}
		hlog := log.With("screen", i)
		if s.program {
			hlog = log.With("program", i-cfg.Screens.Max)
		}
		s.hub = stream.NewHub(hlog, func(ctx context.Context, lim stream.Limits, onPacket func(capture.Packet)) error {
			var open capture.Opener
			if waitCapturable(ctx, 10*time.Second) { // UAC dialog or lock screen: through the helper running as SYSTEM
				open = secure.Open
				hlog.Info("capturing the secure desktop through the helper")
			}
			a, out, virtual, err := m.output(i)
			if err != nil {
				return err
			}
			c := cfg
			c.Capture.Output = out
			if t := s.target.Load(); t != nil {
				c.Capture.Region = t.region
			}
			if virtual { // the resolution already follows the window, do not scale
				c.Capture.Width, c.Capture.Height = 0, 0
			}
			c.LimitFPS(c.Screens.Framerate)
			c.LimitFPS(lim.FPS)
			c.SetBitrate(lim.Mbit)
			c.LimitFPS(lim.SlowFPS)
			c.Throttle(lim.Percent)
			c.Capture.Small = lim.Small
			c.Capture.DrawMouse = c.Capture.DrawMouse && !lim.Cursor
			if lim.NetFPS > 0 {
				c.Capture.Framerate = min(c.Capture.Framerate, lim.NetFPS)
			}
			if c.Encoder.Chroma = "420"; lim.Full && cfg.Encoder.Chroma != "420" {
				c.Encoder.Chroma = "444"
			}
			return capture.RunVia(ctx, c, a, hlog, onPacket, open)
		})
		m.slots = append(m.slots, s)
	}
	return m
}

// Attach registers a client for screen idx. w/h is the size of the client's window (for virtual monitors).
// When changed is closed, the mode has changed: the client has to disconnect and register again.
func (m *Manager) Attach(idx, w, h int, dpr float64, zoom int) (hub *stream.Hub, info Info, changed <-chan struct{}, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if idx < 0 || idx >= m.cfg.Screens.Max {
		return nil, Info{}, nil, fmt.Errorf("there is no screen %d (at most %d)", idx+1, m.cfg.Screens.Max)
	}
	if m.mode == "" {
		if err := m.beginLocked(); err != nil {
			return nil, Info{}, nil, err
		}
	}
	s := m.slots[idx]
	if m.mode == ModePhysical {
		if idx >= len(m.physical) {
			return nil, Info{}, nil, fmt.Errorf("screen %d: only %d physical monitor(s)", idx+1, len(m.physical))
		}
		s.setName(m.physical[idx])
	} else if err := m.ensureVirtualLocked(s, w, h, dpr, zoom); err != nil {
		m.endIfIdleLocked()
		return nil, Info{}, nil, err
	}
	s.refs++
	if s.teardown != nil {
		s.teardown.Stop()
		s.teardown = nil
	}
	return s.hub, m.infoLocked(s), m.changed, nil
}

// Join adds a viewer to a screen somebody is already using. It never changes the size of the monitor.
func (m *Manager) Join(idx int) (hub *stream.Hub, info Info, changed <-chan struct{}, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if idx < 0 || idx >= len(m.slots) || m.mode == "" || m.slots[idx].refs == 0 {
		return nil, Info{}, nil, errors.New("nobody is using this screen right now")
	}
	s := m.slots[idx]
	s.refs++
	return s.hub, m.infoLocked(s), m.changed, nil
}

// Hold keeps a screen alive for a recording, even if all browsers disconnect. When the mode changes (monitors switched
// on or off), it joins the new session as soon as somebody uses the screen again.
func (m *Manager) Hold(idx int) (*record.Screen, error) {
	_, _, changed, err := m.Join(idx)
	if err != nil {
		return nil, err
	}
	return &record.Screen{
		Output: func() (int, int, error) {
			select {
			case <-changed:
				_, _, ch, err := m.Join(idx)
				if err != nil {
					return 0, 0, err
				}
				changed = ch
			default:
			}
			return m.Output(idx)
		},
		Release: func() { m.Detach(idx, changed) },
	}, nil
}

// Output returns adapter and DXGI output of an active screen.
func (m *Manager) Output(idx int) (adapter, out int, err error) {
	adapter, out, _, err = m.output(idx)
	return
}

// Resize adapts a virtual screen to a new window size (physical: no effect).
func (m *Manager) Resize(idx, w, h int, dpr float64, zoom int) (Info, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if idx < 0 || idx >= len(m.slots) {
		return Info{}, false, errors.New("invalid screen")
	}
	s := m.slots[idx]
	if m.mode != ModeVirtual && !s.program || s.refs == 0 || s.program && s.app == nil {
		return m.infoLocked(s), false, nil
	}
	pw, ph, pct := m.targetFor(s, w, h, dpr, zoom)
	if s.virt != nil && pw == s.w && ph == s.h && pct == s.want {
		return m.infoLocked(s), false, nil
	}
	err := m.ensureVirtualLocked(s, w, h, dpr, zoom)
	return m.infoLocked(s), err == nil, err
}

// Detach unregisters a client. If nobody uses the screen any more, it is removed after cfg.Screens.Idle.
// changed comes from Attach.
func (m *Manager) Detach(idx int, changed <-chan struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	select {
	case <-changed:
		return // this session is already gone
	default:
	}
	s := m.slots[idx]
	if s.refs--; s.refs > 0 {
		return
	}
	s.refs = 0
	s.teardown = time.AfterFunc(time.Duration(m.cfg.Screens.Idle)*time.Second, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if s.refs > 0 || s.teardown == nil {
			return
		}
		s.teardown = nil
		m.teardownLocked(s)
		m.endIfIdleLocked()
	})
}

// Rect returns the current position of the screen on the desktop (for input and for fetching windows).
func (m *Manager) Rect(idx int) (display.Rect, error) {
	a, out, _, err := m.output(idx)
	if err != nil {
		return display.Rect{}, err
	}
	r, err := display.OutputRect(a, out)
	if t := m.slots[idx].target.Load(); err == nil && t != nil && t.region.W > 0 && t.region.H > 0 {
		g := t.region
		r = display.Rect{Left: r.Left + int32(g.X), Top: r.Top + int32(g.Y), Right: r.Left + int32(g.X+g.W), Bottom: r.Top + int32(g.Y+g.H)}
	}
	return r, err
}

// Gather moves all windows to screen idx. Windows on the monitors of programs stay there.
func (m *Manager) Gather(idx int) (int, error) {
	if idx < 0 || idx >= m.cfg.Screens.Max {
		return 0, errors.New("invalid screen")
	}
	r, err := m.Rect(idx)
	if err != nil {
		return 0, err
	}
	return winmgmt.Gather(r, m.programRects()...), nil
}

// Stop removes everything when shutting down.
func (m *Manager) Stop() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.slots {
		if s.teardown != nil {
			s.teardown.Stop()
			s.teardown = nil
		}
		m.teardownLocked(s)
	}
	m.endIfIdleLocked()
}

// End removes the virtual monitors at once instead of after cfg.Screens.Idle. It fails while somebody uses a screen.
func (m *Manager) End() error {
	m.mu.Lock()
	used := slices.ContainsFunc(m.slots, func(s *slot) bool { return s.refs > 0 })
	m.mu.Unlock()
	if used {
		return errors.New("a screen is still in use")
	}
	m.Stop()
	return nil
}

// output finds adapter and DXGI output for the encoder (the indices change with the layout).
func (m *Manager) output(idx int) (adapter, out int, virtual bool, err error) {
	if idx < 0 || idx >= len(m.slots) {
		return 0, 0, false, errors.New("invalid screen")
	}
	t := m.slots[idx].target.Load()
	if t == nil {
		return 0, 0, false, fmt.Errorf("screen %d is not active", idx+1)
	}
	name, virtual := t.name, t.virtual
	a, err := display.ResolveAdapter(m.cfg.Capture.Adapter)
	if err != nil {
		return 0, 0, false, err
	}
	o, err := display.FindOutput(a, name)
	if err != nil {
		return 0, 0, false, err
	}
	return a, o.Index, virtual, nil
}

// beginLocked decides the mode for the new session.
func (m *Manager) beginLocked() error {
	a, err := display.ResolveAdapter(m.cfg.Capture.Adapter)
	if err != nil {
		return err
	}
	outs, err := display.Outputs(a)
	if err != nil {
		return err
	}
	sort.Slice(outs, func(i, j int) bool {
		if outs[i].Rect.Left != outs[j].Rect.Left {
			return outs[i].Rect.Left < outs[j].Rect.Left
		}
		return outs[i].Rect.Top < outs[j].Rect.Top
	})
	m.physical, m.prevPrimary = nil, ""
	for _, o := range outs {
		m.physical = append(m.physical, o.Name)
		if o.Rect.Left == 0 && o.Rect.Top == 0 {
			m.prevPrimary = o.Name
		}
	}
	// If no P620 monitor is at 0,0 (for example Windows picked the Proxmox display after a crash with a virtual
	// primary screen), the left one counts as primary.
	if m.prevPrimary == "" && len(m.physical) > 0 {
		m.prevPrimary = m.physical[0]
	}
	// The primary screen first (screen 1), the others from left to right.
	for i, n := range m.physical {
		if n == m.prevPrimary && i > 0 {
			copy(m.physical[1:i+1], m.physical[:i])
			m.physical[0] = n
		}
	}

	mode := m.cfg.Screens.Mode
	if mode == "auto" {
		on := display.PoweredOn(m.physical)
		mode = ModeVirtual
		if len(on) > 0 {
			mode = ModePhysical
		}
		m.log.Info("monitors checked (DDC/CI)", "physical", m.physical, "on", len(on), "mode", mode)
	}
	if mode == ModeVirtual {
		if err := m.openDeviceLocked(a); err != nil {
			if m.cfg.Screens.Mode == "virtual" || len(m.physical) == 0 {
				return err
			}
			m.log.Warn("virtual monitors not available, streaming the physical ones", "err", err)
			mode = ModePhysical
		}
	}
	m.mode = mode
	m.changed = make(chan struct{})
	m.startWatchLocked()
	return nil
}

func (m *Manager) openDeviceLocked(adapter int) error {
	dev, err := vdisplay.Open()
	if err != nil {
		return err
	}
	lo, hi, err := display.AdapterLUID(adapter)
	if err == nil {
		err = dev.SetRenderAdapter(lo, hi)
	}
	if err != nil {
		dev.Close()
		return fmt.Errorf("render GPU for virtual monitors: %w", err)
	}
	m.dev = dev
	// Without a regular ping the driver removes the monitors (protection in case winstream crashes).
	ctx, cancel := context.WithCancel(context.Background())
	m.pingStop = cancel
	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				_ = dev.Ping()
			}
		}
	}()
	return nil
}

// endIfIdleLocked ends the session when no screen is active any more.
func (m *Manager) endIfIdleLocked() {
	for _, s := range m.slots {
		if s.refs > 0 || s.virt != nil || s.teardown != nil {
			return
		}
	}
	if m.watchStop != nil {
		m.watchStop()
		m.watchStop = nil
	}
	if m.pingStop != nil {
		m.pingStop()
		m.pingStop = nil
	}
	if m.dev != nil {
		m.dev.Close()
		m.dev = nil
	}
	if m.mode != "" {
		m.log.Info("session ended", "mode", m.mode)
	}
	m.mode = ""
}

func (m *Manager) teardownLocked(s *slot) {
	s.hub.Stop()
	m.releaseAppLocked(s)
	if s.virt != nil {
		m.pauseAll()
		defer m.resumeAll()
		m.removeVirtualLocked(s)
		if s.idx == 0 {
			m.restorePrimaryLocked()
		}
	}
	s.setName("")
}

func (s *slot) setName(name string) {
	s.name = name
	if name == "" {
		s.target.Store(nil)
		return
	}
	s.target.Store(&capTarget{name: name, virtual: s.virt != nil})
}

// pauseAll ends all encoders and waits for them. Every change of the layout takes the access away from all
// captures anyway; this way no monitor disappears while FFmpeg is still capturing it.
func (m *Manager) pauseAll() {
	for _, s := range m.slots {
		s.hub.Pause()
	}
}

func (m *Manager) resumeAll() {
	for _, s := range m.slots {
		s.hub.Resume()
	}
}

func (m *Manager) removeVirtualLocked(s *slot) {
	if err := m.dev.Remove(*s.virt); err != nil {
		m.log.Warn("remove virtual monitor", "screen", s.idx, "err", err)
	} else {
		m.log.Info("virtual monitor removed", "screen", s.idx, "name", s.name)
	}
	s.virt = nil
	s.setName("")
}

func (m *Manager) restorePrimaryLocked() {
	if m.prevPrimary == "" {
		return
	}
	// Only store a purely physical layout permanently in Windows.
	save := true
	for _, s := range m.slots {
		save = save && s.virt == nil
	}
	var err error
	for range 10 { // after removing a monitor Windows needs a moment for the new layout
		time.Sleep(200 * time.Millisecond)
		if err = display.SetPrimary(m.prevPrimary, save); err == nil {
			m.log.Info("primary screen restored", "name", m.prevPrimary)
			return
		}
	}
	m.log.Warn("restore primary screen", "name", m.prevPrimary, "err", err)
}

// ensureVirtualLocked creates the virtual monitor for s with w×h (an existing one of another size is replaced).
func (m *Manager) ensureVirtualLocked(s *slot, cssW, cssH int, dpr float64, zoom int) error {
	w, h, pct := m.targetFor(s, cssW, cssH, dpr, zoom)
	if s.virt != nil && s.w == w && s.h == h {
		if pct != s.want {
			s.want = pct
			s.scale, _ = display.SetScale(s.name, pct)
		}
		return nil
	}
	m.pauseAll()
	defer m.resumeAll()
	s.hub.FullRate() // different size, different load
	if s.virt != nil {
		m.removeVirtualLocked(s)
	}
	t0 := time.Now()
	mon, err := m.dev.Add(uint32(w), uint32(h), uint32(m.cfg.Screens.Refresh), fmt.Sprintf("winstream %d", s.idx+1), fmt.Sprintf("WS%04d", s.idx+1))
	if err != nil {
		return err
	}
	s.virt, s.w, s.h = &mon, w, h

	// Find the GDI names and wait until DXGI knows the monitor (ddagrab needs it there).
	name := ""
	var got display.Rect
	for time.Since(t0) < 5*time.Second && got.W() == 0 {
		if name == "" {
			name, _ = display.TargetSourceName(mon.LUIDLow, mon.LUIDHigh, mon.TargetID)
		}
		if name != "" {
			if a, err := display.ResolveAdapter(m.cfg.Capture.Adapter); err == nil {
				if o, err := display.FindOutput(a, name); err == nil {
					got = o.Rect
					break
				}
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if got.W() == 0 {
		m.removeVirtualLocked(s)
		return fmt.Errorf("virtual monitor %dx%d does not appear", w, h)
	}
	s.setName(name)
	m.log.Info("virtual monitor", "screen", s.idx, "name", name, "size", fmt.Sprintf("%dx%d", w, h), "ms", time.Since(t0).Milliseconds())
	if int(got.W()) != w || int(got.H()) != h {
		m.fixSizeLocked(s, w, h, got)
	}
	s.want = pct
	if sc, err := display.SetScale(name, pct); err != nil {
		m.log.Warn("set scaling", "screen", s.idx, "err", err)
	} else {
		s.scale = sc
		m.log.Info("scaling", "screen", s.idx, "wanted", pct, "actual", sc)
	}
	if s.program {
		m.placeAppLocked(s) // before the encoders start again: they need the region
	}

	if s.idx == 0 {
		if err := display.SetPrimary(name, false); err != nil {
			m.log.Warn("set primary screen", "name", name, "err", err)
		}
		// The physical monitors are off: move all windows to the new primary screen.
		go func() {
			time.Sleep(300 * time.Millisecond)
			if n, err := m.Gather(0); err == nil && n > 0 {
				m.log.Info("windows gathered", "count", n)
			}
		}()
	}
	return nil
}

// Stalled reports whether a client of some screen has not received a picture for 30 s. Without dup_frames that is
// normal for a still picture. Taking the lock is intended: if the manager hangs, /healthz does not answer either.
func (m *Manager) Stalled() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.slots {
		if m.cfg.Capture.DupFrames && s.hub.Stalled(30*time.Second) {
			return true
		}
	}
	return false
}

// Status describes a screen for /healthz.
type Status struct {
	Screen int    `json:"screen"`
	Name   string `json:"name"`
	Size   string `json:"size"`
	Scale  int    `json:"scale,omitempty"` // Windows scaling in percent (virtual)
	stream.Status
}

// Status returns the mode ("idle" without a session) and all screens somebody is watching.
func (m *Manager) Status() (mode string, list []Status) {
	m.mu.Lock()
	defer m.mu.Unlock()
	list = []Status{}
	if m.mode == "" {
		return "idle", list
	}
	for _, s := range m.slots {
		if s.refs > 0 {
			in := m.infoLocked(s)
			list = append(list, Status{s.idx + 1, in.Name, fmt.Sprintf("%dx%d", in.W, in.H), in.Scale, s.hub.Status()})
		}
	}
	return m.mode, list
}

// Users reports how many clients are using the screen.
func (m *Manager) Users(idx int) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if idx < 0 || idx >= len(m.slots) {
		return 0
	}
	return m.slots[idx].refs
}

// fixSizeLocked corrects the resolution when Windows has restored an older layout with an old resolution for
// the new monitor.
func (m *Manager) fixSizeLocked(s *slot, w, h int, got display.Rect) {
	want := fmt.Sprintf("%dx%d", w, h)
	err := display.SetSize(s.name, w, h)
	actual := got
	for t := time.Now(); err == nil && time.Since(t) < 2*time.Second; time.Sleep(50 * time.Millisecond) {
		r, e := m.Rect(s.idx)
		if e != nil {
			continue
		}
		if actual = r; int(r.W()) == w && int(r.H()) == h {
			m.log.Info("resolution corrected", "screen", s.idx, "was", fmt.Sprintf("%dx%d", got.W(), got.H()), "now", want)
			return
		}
	}
	m.log.Warn("Windows has set a different resolution", "screen", s.idx, "wanted", want,
		"actual", fmt.Sprintf("%dx%d", actual.W(), actual.H()), "err", err)
}

func (m *Manager) infoLocked(s *slot) Info {
	count := m.cfg.Screens.Max
	if m.mode == ModePhysical {
		count = min(count, len(m.physical))
	}
	in := Info{Type: "screen", Index: s.idx, Count: count, Mode: m.mode, Name: s.name,
		Power: m.cfg.Screens.Mode == "auto" && len(m.physical) > 0}
	if s.virt != nil {
		in.Scale = s.scale
	}
	if s.name != "" { // the actual size, not the wanted one
		if a, err := display.ResolveAdapter(m.cfg.Capture.Adapter); err == nil {
			if o, err := display.FindOutput(a, s.name); err == nil {
				in.W, in.H = o.Rect.W(), o.Rect.H()
			}
		}
	}
	if s.program {
		in.Type, in.Index = "app", s.idx
		if s.app != nil {
			in.App = s.app.title
		}
		if t := s.target.Load(); t != nil && t.region.W > 0 && t.region.H > 0 {
			in.W, in.H = int32(t.region.W), int32(t.region.H) // the picture shows only the work area
		}
	}
	return in
}

// clampSize limits to sensible values and even edge lengths (H.264 with 4:2:0).
// Windows that are too small or too large are scaled proportionally to keep the aspect ratio
// (otherwise a narrow, tall window would get an almost square monitor with borders).
func clampSize(w, h int) (int, int) {
	const minW, minH, maxW, maxH = 640, 480, 3840, 2160
	fw, fh := float64(max(w, 1)), float64(max(h, 1))
	if f := max(minW/fw, minH/fh); f > 1 {
		fw, fh = fw*f, fh*f
	}
	if f := min(maxW/fw, maxH/fh); f < 1 {
		fw, fh = fw*f, fh*f
	}
	w = max(minW, min(int(fw+0.5), maxW)) &^ 1
	h = max(minH, min(int(fh+0.5), maxH)) &^ 1
	return w, h
}

// target converts the window size (CSS pixels) with the client's pixel density into the resolution of the
// virtual monitor and returns the matching Windows scaling. So text stays sharp and equally large on Retina
// displays and phones. The number of pixels is limited (screens.max_pixels), so that the P620 can keep up.
func (m *Manager) target(cssW, cssH int, dpr float64, zoom int) (w, h, pct int) {
	if !m.cfg.Screens.HiDPI || dpr < 1 || dpr > 4 {
		dpr = 1
	}
	// zoom (percent, chosen by the user) changes the size of the content, not the sharpness: above 100 only the
	// Windows scaling rises. Below 100 Windows renders more pixels than the window has, if necessary.
	z := 1.0
	if zoom > 0 {
		z = float64(max(50, min(zoom, 300))) / 100
	}
	ratio := max(dpr, 1/z)
	fw, fh := float64(cssW)*ratio, float64(cssH)*ratio
	if px, lim := fw*fh, float64(m.cfg.Screens.MaxPixels); lim > 0 && px > lim {
		f := math.Sqrt(lim / px)
		fw, fh = fw*f, fh*f
	}
	w, h = clampSize(int(fw+0.5), int(fh+0.5))
	pct = 100
	if cssW > 0 {
		pct = int(math.Round(float64(w) / float64(cssW) * z * 100))
	}
	return w, h, max(100, pct)
}

// Measure switches the measuring clock (timestamp in the picture) on screen idx on or off (counted per client).
func (m *Manager) Measure(idx int, on bool) {
	if idx < 0 || idx >= len(m.slots) {
		return
	}
	m.mu.Lock()
	s := m.slots[idx]
	var stop *winmgmt.Clock
	switch {
	case on:
		s.measure++
		if s.clock == nil {
			s.clock = winmgmt.StartClock(func() (display.Rect, error) { return m.Rect(idx) })
			m.log.Info("measuring clock on", "screen", idx)
		}
	case s.measure > 0:
		s.measure--
		if s.measure == 0 {
			stop, s.clock = s.clock, nil
		}
	}
	m.mu.Unlock()
	if stop != nil { // outside the lock: the clock may still ask for Rect while ending
		stop.Stop()
		m.log.Info("measuring clock off", "screen", idx)
	}
}

// waitCapturable waits until the desktop can be captured, but not longer than limit (RDP, for example). It returns
// true when the secure desktop has to be captured through the helper.
func waitCapturable(ctx context.Context, limit time.Duration) bool {
	for t := time.Now(); time.Since(t) < limit && ctx.Err() == nil; time.Sleep(100 * time.Millisecond) {
		if !desk.Attached() {
			continue
		}
		if desk.InputDesktop() == "Default" {
			return false
		}
		if secure.Active() && secure.Ready() {
			return true
		}
	}
	return false
}
