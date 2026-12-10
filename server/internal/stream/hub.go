// Package stream verteilt Encoder-Frames an verbundene Clients und steuert den Encoder-Lebenszyklus.
package stream

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"

	"winstream/server/internal/capture"
)

// Nachrichtentyp im Binärprotokoll (siehe docs/protokoll.md).
const (
	MsgVideo   = 1
	MsgAudio   = 2
	FlagKey    = 1
	HeaderSize = 14
)

// Frame ist eine fertig serialisierte Video-Nachricht, die alle Clients gemeinsam (nur lesend) nutzen.
type Frame struct {
	Key bool
	Msg []byte
}

// AudioMessage verpackt ein Opus-Paket mit demselben Kopf wie ein Bild.
func AudioMessage(seq uint32, opus []byte) []byte {
	msg := make([]byte, HeaderSize, HeaderSize+len(opus))
	msg[0] = MsgAudio
	binary.BigEndian.PutUint64(msg[2:10], uint64(time.Now().UnixMicro()))
	binary.BigEndian.PutUint32(msg[10:14], seq)
	return append(msg, opus...)
}

// StreamConfig wird als JSON-Textnachricht an Clients geschickt.
type StreamConfig struct {
	Type        string `json:"type"`
	Codec       string `json:"codec"`
	Description string `json:"description"`
	Gen         int    `json:"gen"`
}

// Prefs sind die Einstellungen eines Browsers.
type Prefs struct {
	Full   bool // kann und will volle Farbauflösung (4:4:4)
	Cursor bool // zeichnet den Mauszeiger selbst, im Video fällt er weg
	Mbit   int  // höchste Bitrate in Mbit/s, 0 = wie konfiguriert
	FPS    int  // höchste Bildrate, 0 = wie konfiguriert
}

// Limits passt einen Encoder-Lauf an die Clients an. Alle Clients eines Bildschirms teilen sich einen Encoder,
// deshalb gilt jeweils der sparsamste Wunsch.
type Limits struct {
	Prefs
	SlowFPS int  // > 0: Bildrate wegen eines überlasteten Browsers gesenkt
	Percent int  // Anteil der Bitrate, gesenkt bei langsamem Netz
	Small   bool // Bild auf zwei Drittel verkleinern (sehr langsames Netz)
	NetFPS  int  // > 0: Bildrate wegen des Netzes begrenzt, ohne die Bitrate weiter zu senken
}

// rate zählt Bilder und Daten in Fenstern von einer Sekunde.
type rate struct {
	start         time.Time
	frames, bytes int
	fps, mbit     float64
}

func (r *rate) add(now time.Time, size int) {
	if d := now.Sub(r.start); d >= time.Second {
		r.fps, r.mbit = float64(r.frames)/d.Seconds(), float64(r.bytes)*8/1e6/d.Seconds()
		r.start, r.frames, r.bytes = now, 0, 0
	}
	r.frames++
	r.bytes += size
}

// Status beschreibt den laufenden Strom eines Bildschirms.
type Status struct {
	FPS     float64 `json:"fps"`
	Mbit    float64 `json:"mbit"`
	Color   string  `json:"color"`   // 4:4:4 | 4:2:0
	Quality int     `json:"quality"` // Prozent, gesenkt bei langsamem Netz
}

func (h *Hub) Status() Status {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := Status{Color: "4:2:0", Quality: netSteps[h.net.step].Percent}
	if h.cfgFull {
		s.Color = "4:4:4"
	}
	if time.Since(h.rate.start) < 3*time.Second { // sonst kommt gerade nichts
		s.FPS, s.Mbit = math.Round(h.rate.fps), math.Round(h.rate.mbit*10)/10
	}
	return s
}

// Runner startet einen Encoder-Lauf; er endet, wenn ctx beendet wird.
type Runner func(ctx context.Context, lim Limits, onPacket func(capture.Packet)) error

type Hub struct {
	log    *slog.Logger
	runner Runner

	mu       sync.Mutex
	clients  map[*Client]struct{}
	cfgMsg   []byte
	cfgFull  bool // cfgMsg beschreibt einen 4:4:4-Strom
	gen      int
	seq      uint32
	rate     rate
	lastPkt  time.Time          // letztes Bild des Encoders (oder Beginn des Wartens darauf)
	cancel   context.CancelFunc // laufender Encoder
	running  bool
	paused   bool          // Bildschirmanordnung wird gerade geändert
	done     chan struct{} // geschlossen, wenn der letzte Encoder-Lauf wirklich beendet ist
	idrGap   time.Duration // aktueller Mindestabstand für IDR-Neustarts
	lastIDR  time.Time
	slow     int // Index in slowFPS: so weit ist die Bildrate wegen eines überlasteten Browsers gesenkt
	net      netControl
	idrTimer *time.Timer
	stopTmr  *time.Timer
}

func NewHub(log *slog.Logger, r Runner) *Hub {
	return &Hub{log: log, runner: r, clients: map[*Client]struct{}{}}
}

const (
	minIDRInterval = 750 * time.Millisecond
	// Kommt ein Client dauerhaft nicht mit, fordert er ständig neue IDRs an. Jeder kostet einen
	// Encoder-Neustart; der Abstand wächst deshalb bis maxIDRInterval und fällt nach idrCalm zurück.
	maxIDRInterval = 12 * time.Second
	idrCalm        = 20 * time.Second
	idrNewClient   = "neuer Client"
	idrSlower      = "niedrigere Bildrate"
	idrPrefs       = "andere Einstellungen"
	idrNet         = "Netz: andere Qualitätsstufe"
	idleStop       = 10 * time.Second
)

// slowFPS sind die Stufen der Bildrate (0 = wie konfiguriert). Meldet der Browser, dass sein Decoder nicht
// nachkommt, hilft ein neuer Keyframe allein nicht: Der Rückstand entsteht sofort wieder.
var slowFPS = []int{0, 30, 20}

// Add registriert einen Client. Läuft der Encoder schon, wird ein IDR angefordert.
func (h *Hub) Add(c *Client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.clients) == 0 {
		h.net = netControl{}
		h.slow = 0 // neuer Versuch mit voller Bildrate
		h.lastPkt = time.Now()
	}
	h.clients[c] = struct{}{}
	c.SendText(h.netMsgLocked())
	if h.stopTmr != nil {
		h.stopTmr.Stop()
		h.stopTmr = nil
	}
	if h.cfgMsg != nil && (c.prefs.Full || !h.cfgFull) { // sonst kommt mit dem Neustart ein passender Strom
		c.SendText(h.cfgMsg)
	}
	if !h.running {
		if !h.paused {
			h.startLocked()
		}
	} else {
		h.requestIDRLocked(idrNewClient)
	}
}

func (h *Hub) Remove(c *Client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	before := h.prefsLocked()
	delete(h.clients, c)
	if len(h.clients) > 0 && h.prefsLocked() != before {
		h.requestIDRLocked(idrPrefs) // dieser Client hat die anderen gebremst
	}
	if len(h.clients) == 0 && h.running && h.stopTmr == nil {
		h.stopTmr = time.AfterFunc(idleStop, func() {
			h.mu.Lock()
			defer h.mu.Unlock()
			if len(h.clients) == 0 && h.stopTmr != nil {
				h.log.Info("keine Clients mehr, Encoder gestoppt")
				h.stopTmr = nil
				h.cancel()
				h.running = false
			}
		})
	}
}

// RequestIDR fordert einen Keyframe an. NVENC unter FFmpeg kennt keinen IDR-Befehl zur Laufzeit,
// daher wird der Encoder neu gestartet (~300 ms); Anfragen werden auf minIDRInterval begrenzt.
func (h *Hub) RequestIDR(reason string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.requestIDRLocked(reason)
}

func (h *Hub) requestIDRLocked(reason string) {
	if !h.running || h.idrTimer != nil {
		return
	}
	h.log.Info("IDR angefordert", "grund", reason)
	since := time.Since(h.lastIDR)
	h.idrGap = nextIDRGap(h.idrGap, since)
	gap := h.idrGap
	if reason == idrNewClient || reason == idrSlower || reason == idrPrefs || reason == idrNet {
		gap = minIDRInterval // wer neu verbindet, soll nicht auf einen langsamen Client warten
	}
	wait := gap - since
	if wait < 0 {
		wait = 0
	}
	h.idrTimer = time.AfterFunc(wait, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.idrTimer = nil
		if h.running {
			h.log.Info("Encoder-Neustart für IDR")
			h.cancel()
			h.startLocked()
		}
	})
}

// Overloaded meldet, dass der Decoder eines Clients nicht nachkommt: eine Stufe langsamer, sonst nur ein IDR.
func (h *Hub) Overloaded() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.running && h.idrTimer == nil && h.slow < len(slowFPS)-1 {
		h.slow++
		h.idrGap = 0 // höchstens len(slowFPS)-1 Mal: ohne lange Wartezeit umschalten
		h.log.Warn("Browser überlastet, Bildrate gesenkt", "fps", slowFPS[h.slow])
		h.requestIDRLocked(idrSlower)
		return
	}
	h.requestIDRLocked("Decoder-Rückstau")
}

// SetPrefs übernimmt die Einstellungen eines Clients. Nach Add startet der Encoder neu, wenn sich dadurch etwas ändert.
func (h *Hub) SetPrefs(c *Client, p Prefs) {
	h.mu.Lock()
	defer h.mu.Unlock()
	before := h.prefsLocked()
	c.prefs = p
	if _, ok := h.clients[c]; ok && h.prefsLocked() != before {
		h.slow = 0 // neuer Versuch mit voller Bildrate
		h.requestIDRLocked(idrPrefs)
	}
}

func (h *Hub) prefsLocked() Prefs {
	p := Prefs{Full: len(h.clients) > 0, Cursor: len(h.clients) > 0}
	for c := range h.clients {
		p.Full = p.Full && c.prefs.Full
		p.Cursor = p.Cursor && c.prefs.Cursor
		p.Mbit = lower(p.Mbit, c.prefs.Mbit)
		p.FPS = lower(p.FPS, c.prefs.FPS)
	}
	return p
}

// lower liefert den kleineren Wert, 0 bedeutet unbegrenzt.
func lower(a, b int) int {
	if a == 0 || (b != 0 && b < a) {
		return b
	}
	return a
}

func (h *Hub) netChangedLocked(text string) {
	h.log.Info(text, "stufe", h.net.step, "prozent", netSteps[h.net.step].Percent)
	for c := range h.clients {
		c.SendText(h.netMsgLocked())
	}
	h.requestIDRLocked(idrNet)
}

// netMsgLocked sagt dem Browser, wie weit die Qualität wegen des Netzes gesenkt ist.
func (h *Hub) netMsgLocked() []byte {
	b, _ := json.Marshal(map[string]any{"type": "net", "percent": netSteps[h.net.step].Percent})
	return b
}

// FullRate hebt die Begrenzung wieder auf; wirkt beim nächsten Encoder-Start.
func (h *Hub) FullRate() {
	h.mu.Lock()
	h.slow = 0
	h.mu.Unlock()
}

// nextIDRGap verdoppelt den Abstand, wenn die letzte Anforderung noch nicht lange her ist.
func nextIDRGap(cur, since time.Duration) time.Duration {
	if cur == 0 || since > idrCalm {
		return minIDRInterval
	}
	return min(cur*2, maxIDRInterval)
}

func (h *Hub) startLocked() {
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	h.running = true
	h.lastIDR = time.Now()
	// Erst starten, wenn der vorige FFmpeg beendet ist: Zwei gleichzeitige Aufnahmen desselben Bildschirms
	// belasten den Grafiktreiber unnötig.
	prev, done := h.done, make(chan struct{})
	h.done = done
	go func() {
		defer close(done)
		if prev != nil {
			<-prev
		}
		if ctx.Err() == nil {
			h.run(ctx)
		}
	}()
}

// run hält den Encoder am Leben, bis ctx beendet wird. Nach einem Fehler wird schnell neu gestartet
// (Änderungen der Bildschirmanordnung beenden ddagrab mit ACCESS_LOST, danach klappt es meist sofort);
// bei wiederholten Fehlern wächst die Pause bis 2 s.
func (h *Hub) run(ctx context.Context) {
	delay := 100 * time.Millisecond
	for {
		start := time.Now()
		h.mu.Lock()
		step := netSteps[h.net.step]
		lim := Limits{Prefs: h.prefsLocked(), SlowFPS: slowFPS[h.slow], Percent: step.Percent, Small: step.Small, NetFPS: step.FPS}
		lim.Full = lim.Full && !step.Sub
		h.mu.Unlock()
		h.log.Info("Encoder startet", "444", lim.Full, "mbit", lim.Mbit, "fps", lim.FPS, "gesenkt", lim.SlowFPS, "prozent", lim.Percent)
		err := h.runner(ctx, lim, h.onPacket)
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) > 10*time.Second {
			delay = 100 * time.Millisecond // lief eine Weile: einmaliger Fehler
		}
		h.log.Error("Encoder-Fehler, Neustart", "in", delay, "err", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(delay*3, 2*time.Second)
	}
}

func (h *Hub) onPacket(p capture.Packet) {
	if p.SeqHeader {
		codec, err := capture.CodecString(p.Data)
		if err != nil {
			h.log.Error("Sequenzheader", "err", err)
			return
		}
		h.mu.Lock()
		h.gen++
		h.cfgFull = strings.HasPrefix(codec, "avc1.f4")
		h.cfgMsg, _ = json.Marshal(StreamConfig{
			Type: "config", Codec: codec, Gen: h.gen,
			Description: base64.StdEncoding.EncodeToString(p.Data),
		})
		for c := range h.clients {
			if c.prefs.Full || !h.cfgFull {
				c.SendText(h.cfgMsg)
			}
		}
		h.mu.Unlock()
		return
	}
	msg := make([]byte, HeaderSize+len(p.Data))
	msg[0] = MsgVideo
	if p.Key {
		msg[1] = FlagKey
	}
	binary.BigEndian.PutUint64(msg[2:10], uint64(time.Now().UnixMicro()))
	h.mu.Lock()
	h.lastPkt = time.Now()
	h.rate.add(h.lastPkt, len(msg))
	h.seq++
	binary.BigEndian.PutUint32(msg[10:14], h.seq)
	copy(msg[HeaderSize:], p.Data)
	f := &Frame{Key: p.Key, Msg: msg}
	stalled := false
	for c := range h.clients {
		stalled = c.Push(f) && !c.Passive || stalled
	}
	now := time.Now()
	switch {
	case stalled && h.net.congested(now):
		h.idrGap = 0 // höchstens len(netSteps)-1 Mal: ohne lange Wartezeit umschalten
		h.netChangedLocked("Netz zu langsam, Qualität gesenkt")
	case stalled:
		h.requestIDRLocked("Client-Puffer voll, Frames verworfen")
	case h.idrTimer == nil && len(h.clients) > 0 && h.net.sent(now, len(msg)):
		h.netChangedLocked("Netz ruhig, Qualität angehoben")
	}
	h.mu.Unlock()
}

// Pause beendet den Encoder und wartet, bis FFmpeg weg ist. Vor jeder Änderung der Bildschirmanordnung
// nötig, damit kein Monitor verschwindet, während er aufgenommen wird. Danach Resume aufrufen.
func (h *Hub) Pause() {
	h.mu.Lock()
	h.paused = true
	if h.running {
		h.cancel()
		h.running = false
	}
	done := h.done
	h.mu.Unlock()
	if done != nil {
		<-done
	}
}

// Resume startet den Encoder wieder, wenn noch Clients da sind.
func (h *Hub) Resume() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.paused = false
	if len(h.clients) > 0 && !h.running {
		h.startLocked()
	}
}

// Stalled meldet, ob Clients schon länger als d vergeblich auf Bilder warten.
func (h *Hub) Stalled(d time.Duration) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.clients) > 0 && time.Since(h.lastPkt) > d
}

// Stop beendet den Encoder (beim Herunterfahren).
func (h *Hub) Stop() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.running {
		h.cancel()
		h.running = false
	}
}

// Drop beendet den Encoder und vergisst alle Clients (der Aufrufer trennt sie).
func (h *Hub) Drop() {
	h.mu.Lock()
	clear(h.clients)
	h.mu.Unlock()
	h.Stop()
}

// SendText schickt allen Clients eine Steuernachricht.
func (h *Hub) SendText(b []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients {
		c.SendText(b)
	}
}
