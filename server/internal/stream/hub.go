// Package stream verteilt Encoder-Frames an verbundene Clients und steuert den Encoder-Lebenszyklus.
package stream

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"winstream/server/internal/capture"
)

// Nachrichtentyp im Binärprotokoll (siehe docs/protokoll.md).
const (
	MsgVideo   = 1
	FlagKey    = 1
	HeaderSize = 14
)

// Frame ist eine fertig serialisierte Video-Nachricht, die alle Clients gemeinsam (nur lesend) nutzen.
type Frame struct {
	Key bool
	Msg []byte
}

// StreamConfig wird als JSON-Textnachricht an Clients geschickt.
type StreamConfig struct {
	Type        string `json:"type"`
	Codec       string `json:"codec"`
	Description string `json:"description"`
	Gen         int    `json:"gen"`
}

// Runner startet einen Encoder-Lauf; er endet, wenn ctx beendet wird. maxFPS > 0 begrenzt die Bildrate.
type Runner func(ctx context.Context, maxFPS int, onPacket func(capture.Packet)) error

type Hub struct {
	log    *slog.Logger
	runner Runner

	mu       sync.Mutex
	clients  map[*Client]struct{}
	cfgMsg   []byte
	gen      int
	seq      uint32
	cancel   context.CancelFunc // laufender Encoder
	running  bool
	paused   bool          // Bildschirmanordnung wird gerade geändert
	done     chan struct{} // geschlossen, wenn der letzte Encoder-Lauf wirklich beendet ist
	idrGap   time.Duration // aktueller Mindestabstand für IDR-Neustarts
	lastIDR  time.Time
	slow     int // Index in slowFPS: so weit ist die Bildrate wegen eines überlasteten Browsers gesenkt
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
		h.slow = 0 // neuer Versuch mit voller Bildrate
	}
	h.clients[c] = struct{}{}
	if h.stopTmr != nil {
		h.stopTmr.Stop()
		h.stopTmr = nil
	}
	if h.cfgMsg != nil {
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
	delete(h.clients, c)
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
	if reason == idrNewClient || reason == idrSlower {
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
		maxFPS := slowFPS[h.slow]
		h.mu.Unlock()
		err := h.runner(ctx, maxFPS, h.onPacket)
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
		h.cfgMsg, _ = json.Marshal(StreamConfig{
			Type: "config", Codec: codec, Gen: h.gen,
			Description: base64.StdEncoding.EncodeToString(p.Data),
		})
		for c := range h.clients {
			c.SendText(h.cfgMsg)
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
	h.seq++
	binary.BigEndian.PutUint32(msg[10:14], h.seq)
	copy(msg[HeaderSize:], p.Data)
	f := &Frame{Key: p.Key, Msg: msg}
	for c := range h.clients {
		if c.Push(f) {
			h.requestIDRLocked("Client-Puffer voll, Frames verworfen")
		}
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
