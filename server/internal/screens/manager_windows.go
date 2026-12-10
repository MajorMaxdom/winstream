// Package screens verwaltet die streambaren Bildschirme: entweder die physischen Monitore der GPU oder
// virtuelle Monitore (SudoVDA), deren Auflösung dem Browserfenster folgt. Jeder Bildschirm hat einen
// eigenen Encoder (stream.Hub); jedes Browserfenster zeigt genau einen davon.
//
// Der Modus wird entschieden, wenn der erste Client kommt und kein Bildschirm aktiv ist:
// physische Monitore eingeschaltet (DDC/CI) → physisch, sonst virtuell. Danach wacht watch_windows.go über Änderungen.
package screens

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"winstream/server/internal/capture"
	"winstream/server/internal/config"
	"winstream/server/internal/display"
	"winstream/server/internal/record"
	"winstream/server/internal/stream"
	"winstream/server/internal/vdisplay"
	"winstream/server/internal/winmgmt"
)

const (
	ModePhysical = "physical"
	ModeVirtual  = "virtual"
)

// Info beschreibt einen Bildschirm für den Client.
type Info struct {
	Type  string `json:"type"` // "screen"
	Index int    `json:"index"`
	Count int    `json:"count"` // so viele Bildschirme sind in diesem Modus verfügbar
	Mode  string `json:"mode"`
	Name  string `json:"name"`
	W     int32  `json:"w"`
	H     int32  `json:"h"`
	Scale int    `json:"scale"` // Windows-Skalierung in Prozent (virtuell)
	Power bool   `json:"power"` // physische Monitore lassen sich schalten (SetMonitors)
}

// capTarget ist der Monitor, den der Encoder eines Bildschirms aufnimmt. Er wird ohne Manager-Sperre gelesen:
// Während einer Anordnungsänderung wartet der Manager mit gehaltener Sperre auf das Ende der Encoder.
type capTarget struct {
	name    string
	virtual bool
}

type slot struct {
	target   atomic.Pointer[capTarget]
	idx      int
	hub      *stream.Hub
	refs     int
	name     string // \\.\DISPLAYn, der gerade aufgenommen wird
	virt     *vdisplay.Monitor
	w, h     int
	want     int // gewünschte Windows-Skalierung in Prozent
	scale    int // eingestellte Skalierung
	teardown *time.Timer
	measure  int // Clients mit laufender Latenzmessung
	clock    *winmgmt.Clock
}

type Manager struct {
	log *slog.Logger
	cfg config.Config

	mu          sync.Mutex
	mode        string // "" = nichts aktiv
	physical    []string
	prevPrimary string
	slots       []*slot
	dev         *vdisplay.Device
	pingStop    context.CancelFunc
	watchStop   context.CancelFunc
	changed     chan struct{} // gehört zur laufenden Sitzung, wird beim Wechsel des Modus geschlossen
	powering    atomic.Bool   // SetMonitors läuft
}

func New(log *slog.Logger, cfg config.Config) *Manager {
	m := &Manager{log: log, cfg: cfg}
	for i := range cfg.Screens.Max {
		s := &slot{idx: i}
		hlog := log.With("screen", i)
		s.hub = stream.NewHub(hlog, func(ctx context.Context, lim stream.Limits, onPacket func(capture.Packet)) error {
			a, out, virtual, err := m.output(i)
			if err != nil {
				return err
			}
			c := cfg
			c.Capture.Output = out
			if virtual { // Auflösung folgt schon dem Fenster, nicht skalieren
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
			return capture.Run(ctx, c, a, hlog, onPacket)
		})
		m.slots = append(m.slots, s)
	}
	return m
}

// Attach meldet einen Client für Bildschirm idx an. w/h ist die Fenstergröße des Clients (für virtuelle Monitore).
// Wird changed geschlossen, hat der Modus gewechselt: Der Client muss sich trennen und neu anmelden.
func (m *Manager) Attach(idx, w, h int, dpr float64, zoom int) (hub *stream.Hub, info Info, changed <-chan struct{}, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if idx < 0 || idx >= len(m.slots) {
		return nil, Info{}, nil, fmt.Errorf("Bildschirm %d gibt es nicht (höchstens %d)", idx+1, len(m.slots))
	}
	if m.mode == "" {
		if err := m.beginLocked(); err != nil {
			return nil, Info{}, nil, err
		}
	}
	s := m.slots[idx]
	if m.mode == ModePhysical {
		if idx >= len(m.physical) {
			return nil, Info{}, nil, fmt.Errorf("Bildschirm %d: nur %d physische(r) Monitor(e)", idx+1, len(m.physical))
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

// Resize passt einen virtuellen Bildschirm an eine neue Fenstergröße an (physisch: ohne Wirkung).
func (m *Manager) Resize(idx, w, h int, dpr float64, zoom int) (Info, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if idx < 0 || idx >= len(m.slots) {
		return Info{}, false, errors.New("ungültiger Bildschirm")
	}
	s := m.slots[idx]
	if m.mode != ModeVirtual || s.refs == 0 {
		return m.infoLocked(s), false, nil
	}
	pw, ph, pct := m.target(w, h, dpr, zoom)
	if s.virt != nil && pw == s.w && ph == s.h && pct == s.want {
		return m.infoLocked(s), false, nil
	}
	err := m.ensureVirtualLocked(s, w, h, dpr, zoom)
	return m.infoLocked(s), err == nil, err
}

// Detach meldet einen Client ab. Ist der Bildschirm danach ungenutzt, wird er nach cfg.Screens.Idle abgebaut.
// changed stammt von Attach.
func (m *Manager) Detach(idx int, changed <-chan struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	select {
	case <-changed:
		return // diese Sitzung ist schon abgebaut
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

// Rect liefert die aktuelle Position des Bildschirms auf dem Desktop (für Eingabe und Fenster-Holen).
func (m *Manager) Rect(idx int) (display.Rect, error) {
	a, out, _, err := m.output(idx)
	if err != nil {
		return display.Rect{}, err
	}
	return display.OutputRect(a, out)
}

// Gather holt alle Fenster auf Bildschirm idx.
func (m *Manager) Gather(idx int) (int, error) {
	r, err := m.Rect(idx)
	if err != nil {
		return 0, err
	}
	return winmgmt.Gather(r), nil
}

// Stop baut beim Herunterfahren alles ab.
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

// output bestimmt Adapter und DXGI-Ausgabe für den Encoder (Indizes ändern sich mit der Anordnung).
func (m *Manager) output(idx int) (adapter, out int, virtual bool, err error) {
	if idx < 0 || idx >= len(m.slots) {
		return 0, 0, false, errors.New("ungültiger Bildschirm")
	}
	t := m.slots[idx].target.Load()
	if t == nil {
		return 0, 0, false, fmt.Errorf("Bildschirm %d ist nicht aktiv", idx+1)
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

// beginLocked entscheidet den Modus für die neue Sitzung.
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
	// Liegt kein P620-Monitor auf 0,0 (z. B. nach einem Absturz mit virtuellem Hauptbildschirm hat Windows
	// die Proxmox-Anzeige gewählt), gilt der linke als Hauptbildschirm.
	if m.prevPrimary == "" && len(m.physical) > 0 {
		m.prevPrimary = m.physical[0]
	}
	// Der Hauptbildschirm zuerst (Bildschirm 1), die übrigen von links nach rechts.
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
		m.log.Info("Monitore geprüft (DDC/CI)", "physisch", m.physical, "eingeschaltet", len(on), "modus", mode)
	}
	if mode == ModeVirtual {
		if err := m.openDeviceLocked(a); err != nil {
			if m.cfg.Screens.Mode == "virtual" || len(m.physical) == 0 {
				return err
			}
			m.log.Warn("virtuelle Monitore nicht verfügbar, streame die physischen", "err", err)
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
		return fmt.Errorf("Render-GPU für virtuelle Monitore: %w", err)
	}
	m.dev = dev
	// Ohne regelmäßigen Ping entfernt der Treiber die Monitore (Schutz, falls winstream abstürzt).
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

// endIfIdleLocked beendet die Sitzung, wenn kein Bildschirm mehr aktiv ist.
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
		m.log.Info("Sitzung beendet", "modus", m.mode)
	}
	m.mode = ""
}

func (m *Manager) teardownLocked(s *slot) {
	s.hub.Stop()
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

// pauseAll beendet alle Encoder und wartet auf ihr Ende. Jede Änderung der Anordnung entzieht ohnehin allen
// Aufnahmen den Zugriff; so verschwindet kein Monitor, während FFmpeg ihn noch aufnimmt.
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
		m.log.Warn("virtuellen Monitor entfernen", "screen", s.idx, "err", err)
	} else {
		m.log.Info("virtueller Monitor entfernt", "screen", s.idx, "name", s.name)
	}
	s.virt = nil
	s.setName("")
}

func (m *Manager) restorePrimaryLocked() {
	if m.prevPrimary == "" {
		return
	}
	// Nur eine rein physische Anordnung dauerhaft in Windows speichern.
	save := true
	for _, s := range m.slots {
		save = save && s.virt == nil
	}
	var err error
	for range 10 { // nach dem Entfernen braucht Windows einen Moment für die neue Anordnung
		time.Sleep(200 * time.Millisecond)
		if err = display.SetPrimary(m.prevPrimary, save); err == nil {
			m.log.Info("Hauptbildschirm zurückgesetzt", "name", m.prevPrimary)
			return
		}
	}
	m.log.Warn("Hauptbildschirm zurücksetzen", "name", m.prevPrimary, "err", err)
}

// ensureVirtualLocked legt den virtuellen Monitor für s in w×h an (ein vorhandener anderer Größe wird ersetzt).
func (m *Manager) ensureVirtualLocked(s *slot, cssW, cssH int, dpr float64, zoom int) error {
	w, h, pct := m.target(cssW, cssH, dpr, zoom)
	if s.virt != nil && s.w == w && s.h == h {
		if pct != s.want {
			s.want = pct
			s.scale, _ = display.SetScale(s.name, pct)
		}
		return nil
	}
	m.pauseAll()
	defer m.resumeAll()
	s.hub.FullRate() // andere Größe, andere Last
	if s.virt != nil {
		m.removeVirtualLocked(s)
	}
	t0 := time.Now()
	mon, err := m.dev.Add(uint32(w), uint32(h), uint32(m.cfg.Screens.Refresh), fmt.Sprintf("winstream %d", s.idx+1), fmt.Sprintf("WS%04d", s.idx+1))
	if err != nil {
		return err
	}
	s.virt, s.w, s.h = &mon, w, h

	// GDI-Namen bestimmen und warten, bis DXGI den Monitor kennt (ddagrab braucht ihn dort).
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
		return fmt.Errorf("virtueller Monitor %dx%d erscheint nicht", w, h)
	}
	s.setName(name)
	m.log.Info("virtueller Monitor", "screen", s.idx, "name", name, "size", fmt.Sprintf("%dx%d", w, h), "ms", time.Since(t0).Milliseconds())
	if int(got.W()) != w || int(got.H()) != h {
		m.fixSizeLocked(s, w, h, got)
	}
	s.want = pct
	if sc, err := display.SetScale(name, pct); err != nil {
		m.log.Warn("Skalierung setzen", "screen", s.idx, "err", err)
	} else {
		s.scale = sc
		m.log.Info("Skalierung", "screen", s.idx, "gewünscht", pct, "ist", sc)
	}

	if s.idx == 0 {
		if err := display.SetPrimary(name, false); err != nil {
			m.log.Warn("Hauptbildschirm setzen", "name", name, "err", err)
		}
		// Die physischen Monitore sind aus: alle Fenster auf den neuen Hauptbildschirm holen.
		go func() {
			time.Sleep(300 * time.Millisecond)
			if n, err := m.Gather(0); err == nil && n > 0 {
				m.log.Info("Fenster hergeholt", "anzahl", n)
			}
		}()
	}
	return nil
}

// Stalled meldet, ob an einem Bildschirm ein Client seit 30 s kein Bild bekommt. Ohne dup_frames ist das bei
// ruhigem Bild normal. Die Sperre ist Absicht: Hängt der Manager, bleibt auch die Antwort von /healthz aus.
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

// Status beschreibt einen Bildschirm für /healthz.
type Status struct {
	Screen int    `json:"screen"`
	Name   string `json:"name"`
	Size   string `json:"size"`
	Scale  int    `json:"scale,omitempty"` // Windows-Skalierung in Prozent (virtuell)
	stream.Status
}

// Status liefert den Modus ("idle" ohne Sitzung) und alle Bildschirme, die gerade jemand sieht.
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

// Users meldet, wie viele Clients den Bildschirm gerade benutzen.
func (m *Manager) Users(idx int) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if idx < 0 || idx >= len(m.slots) {
		return 0
	}
	return m.slots[idx].refs
}

// fixSizeLocked korrigiert die Auflösung, wenn Windows für den neuen Monitor eine früher gespeicherte
// Anordnung samt alter Auflösung wiederhergestellt hat.
func (m *Manager) fixSizeLocked(s *slot, w, h int, got display.Rect) {
	want := fmt.Sprintf("%dx%d", w, h)
	err := display.SetSize(s.name, w, h)
	ist := got
	for t := time.Now(); err == nil && time.Since(t) < 2*time.Second; time.Sleep(50 * time.Millisecond) {
		r, e := m.Rect(s.idx)
		if e != nil {
			continue
		}
		if ist = r; int(r.W()) == w && int(r.H()) == h {
			m.log.Info("Auflösung korrigiert", "screen", s.idx, "war", fmt.Sprintf("%dx%d", got.W(), got.H()), "ist", want)
			return
		}
	}
	m.log.Warn("Windows hat eine andere Auflösung eingestellt", "screen", s.idx, "gewünscht", want,
		"ist", fmt.Sprintf("%dx%d", ist.W(), ist.H()), "err", err)
}

func (m *Manager) infoLocked(s *slot) Info {
	count := len(m.slots)
	if m.mode == ModePhysical {
		count = min(count, len(m.physical))
	}
	in := Info{Type: "screen", Index: s.idx, Count: count, Mode: m.mode, Name: s.name,
		Power: m.cfg.Screens.Mode == "auto" && len(m.physical) > 0}
	if s.virt != nil {
		in.Scale = s.scale
	}
	if s.name != "" { // tatsächliche Größe, nicht die gewünschte
		if a, err := display.ResolveAdapter(m.cfg.Capture.Adapter); err == nil {
			if o, err := display.FindOutput(a, s.name); err == nil {
				in.W, in.H = o.Rect.W(), o.Rect.H()
			}
		}
	}
	return in
}

// clampSize begrenzt auf sinnvolle Werte und gerade Kantenlängen (H.264 mit 4:2:0).
// Zu kleine oder zu große Fenster werden proportional skaliert, damit das Seitenverhältnis erhalten bleibt
// (sonst entstünde bei einem schmalen, hohen Fenster ein fast quadratischer Monitor mit Rändern).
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

// target rechnet die Fenstergröße (CSS-Pixel) mit der Pixeldichte des Clients in die Auflösung des virtuellen
// Monitors um und liefert die passende Windows-Skalierung. So bleibt Text auf Retina-Displays und Handys
// scharf und gleich groß. Die Pixelzahl ist begrenzt (screens.max_pixels), damit die P620 mitkommt.
func (m *Manager) target(cssW, cssH int, dpr float64, zoom int) (w, h, pct int) {
	if !m.cfg.Screens.HiDPI || dpr < 1 || dpr > 4 {
		dpr = 1
	}
	// zoom (Prozent, Wahl des Benutzers) ändert die Größe der Inhalte, nicht die Schärfe: Über 100 steigt nur
	// die Windows-Skalierung. Unter 100 rendert Windows bei Bedarf mehr Pixel, als das Fenster hat.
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

// Measure schaltet die Messuhr (Zeitstempel im Bild) auf Bildschirm idx ein oder aus (gezählt pro Client).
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
			m.log.Info("Messuhr an", "screen", idx)
		}
	case s.measure > 0:
		s.measure--
		if s.measure == 0 {
			stop, s.clock = s.clock, nil
		}
	}
	m.mu.Unlock()
	if stop != nil { // außerhalb der Sperre: Die Uhr fragt beim Beenden evtl. noch Rect ab
		stop.Stop()
		m.log.Info("Messuhr aus", "screen", idx)
	}
}
