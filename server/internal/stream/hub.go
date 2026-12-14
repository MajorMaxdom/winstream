// Package stream distributes encoder frames to the connected clients and controls the life of the encoder.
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

// Message type in the binary protocol (see docs/protocol.md).
const (
	MsgVideo   = 1
	MsgAudio   = 2
	FlagKey    = 1
	HeaderSize = 14
)

// Frame is a fully serialized video message that all clients share (read-only).
type Frame struct {
	Key bool
	Msg []byte
}

// AudioMessage wraps an Opus packet with the same header as a picture.
func AudioMessage(seq uint32, opus []byte) []byte {
	msg := make([]byte, HeaderSize, HeaderSize+len(opus))
	msg[0] = MsgAudio
	binary.BigEndian.PutUint64(msg[2:10], uint64(time.Now().UnixMicro()))
	binary.BigEndian.PutUint32(msg[10:14], seq)
	return append(msg, opus...)
}

// StreamConfig is sent to clients as a JSON text message.
type StreamConfig struct {
	Type        string `json:"type"`
	Codec       string `json:"codec"`
	Description string `json:"description"`
	Gen         int    `json:"gen"`
}

// Prefs are the settings of a browser.
type Prefs struct {
	Full   bool // can and wants full colour resolution (4:4:4)
	Cursor bool // draws the mouse pointer itself, it is left out of the video
	Mbit   int  // highest bitrate in Mbit/s, 0 = as configured
	FPS    int  // highest frame rate, 0 = as configured
}

// Limits adapts an encoder run to the clients. All clients of a screen share one encoder, so the most modest
// wish applies.
type Limits struct {
	Prefs
	SlowFPS int  // > 0: frame rate lowered because a browser is overloaded
	Percent int  // share of the bitrate, lowered on a slow network
	Small   bool // shrink the picture to two thirds (very slow network)
	NetFPS  int  // > 0: frame rate limited because of the network, without lowering the bitrate further
}

// rate counts pictures and data in windows of one second.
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

// Status describes the running stream of a screen.
type Status struct {
	FPS     float64 `json:"fps"`
	Mbit    float64 `json:"mbit"`
	Color   string  `json:"color"`   // 4:4:4 | 4:2:0
	Quality int     `json:"quality"` // percent, lowered on a slow network
}

func (h *Hub) Status() Status {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := Status{Color: "4:2:0", Quality: netSteps[h.net.step].Percent}
	if h.cfgFull {
		s.Color = "4:4:4"
	}
	if time.Since(h.rate.start) < 3*time.Second { // otherwise nothing is arriving at the moment
		s.FPS, s.Mbit = math.Round(h.rate.fps), math.Round(h.rate.mbit*10)/10
	}
	return s
}

// Runner starts an encoder run; it ends when ctx ends.
type Runner func(ctx context.Context, lim Limits, onPacket func(capture.Packet)) error

type Hub struct {
	log    *slog.Logger
	runner Runner

	mu       sync.Mutex
	clients  map[*Client]struct{}
	cfgMsg   []byte
	cfgFull  bool // cfgMsg describes a 4:4:4 stream
	gen      int
	seq      uint32
	rate     rate
	lastPkt  time.Time          // last picture of the encoder (or the start of waiting for one)
	cancel   context.CancelFunc // running encoder
	running  bool
	paused   bool          // the monitor layout is being changed
	done     chan struct{} // closed when the last encoder run has really ended
	idrGap   time.Duration // current minimum distance of IDR restarts
	lastIDR  time.Time
	slow     int // index in slowFPS: how far the frame rate is lowered because of an overloaded browser
	net      netControl
	idrTimer *time.Timer
	stopTmr  *time.Timer
}

func NewHub(log *slog.Logger, r Runner) *Hub {
	return &Hub{log: log, runner: r, clients: map[*Client]struct{}{}}
}

const (
	minIDRInterval = 750 * time.Millisecond
	// A client that permanently cannot keep up requests IDRs all the time. Each one costs an encoder restart;
	// the distance therefore grows up to maxIDRInterval and falls back after idrCalm.
	maxIDRInterval = 12 * time.Second
	idrCalm        = 20 * time.Second
	idrBacklog     = "decoder backlog" // also sent by the browser, see web/app.js
	idrNewClient   = "new client"
	idrSlower      = "lower frame rate"
	idrPrefs       = "other settings"
	idrNet         = "network: different quality step"
	idleStop       = 10 * time.Second
)

// slowFPS are the steps of the frame rate (0 = as configured). When the browser reports that its decoder cannot
// keep up, a new keyframe alone does not help: the backlog would be back at once.
var slowFPS = []int{0, 30, 20}

// Add registers a client. If the encoder is already running, an IDR is requested.
func (h *Hub) Add(c *Client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.clients) == 0 {
		h.net = netControl{}
		h.slow = 0 // try again with the full frame rate
		h.lastPkt = time.Now()
	}
	h.clients[c] = struct{}{}
	c.SendText(h.netMsgLocked())
	if h.stopTmr != nil {
		h.stopTmr.Stop()
		h.stopTmr = nil
	}
	if h.cfgMsg != nil && (c.prefs.Full || !h.cfgFull) { // otherwise the restart brings a suitable stream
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
		h.requestIDRLocked(idrPrefs) // this client has slowed down the others
	}
	if len(h.clients) == 0 && h.running && h.stopTmr == nil {
		h.stopTmr = time.AfterFunc(idleStop, func() {
			h.mu.Lock()
			defer h.mu.Unlock()
			if len(h.clients) == 0 && h.stopTmr != nil {
				h.log.Info("no clients left, encoder stopped")
				h.stopTmr = nil
				h.cancel()
				h.running = false
			}
		})
	}
}

// RequestIDR requests a keyframe. NVENC under FFmpeg has no IDR command at run time, so the encoder is
// restarted (~300 ms); requests are limited to one per minIDRInterval.
func (h *Hub) RequestIDR(reason string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.requestIDRLocked(reason)
}

func (h *Hub) requestIDRLocked(reason string) {
	if !h.running || h.idrTimer != nil {
		return
	}
	h.log.Info("IDR requested", "reason", reason)
	since := time.Since(h.lastIDR)
	h.idrGap = nextIDRGap(h.idrGap, since)
	gap := h.idrGap
	if reason == idrNewClient || reason == idrSlower || reason == idrPrefs || reason == idrNet {
		gap = minIDRInterval // whoever reconnects should not have to wait for a slow client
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
			h.log.Info("encoder restart for IDR")
			h.cancel()
			h.startLocked()
		}
	})
}

// Overloaded reports that the decoder of a client cannot keep up: one step slower, otherwise only an IDR.
func (h *Hub) Overloaded() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.running && h.idrTimer == nil && h.slow < len(slowFPS)-1 {
		h.slow++
		h.idrGap = 0 // at most len(slowFPS)-1 times: switch without a long wait
		h.log.Warn("browser overloaded, frame rate lowered", "fps", slowFPS[h.slow])
		h.requestIDRLocked(idrSlower)
		return
	}
	h.requestIDRLocked(idrBacklog)
}

// SetPrefs takes over the settings of a client. After Add the encoder restarts if this changes anything.
func (h *Hub) SetPrefs(c *Client, p Prefs) {
	h.mu.Lock()
	defer h.mu.Unlock()
	before := h.prefsLocked()
	c.prefs = p
	if _, ok := h.clients[c]; ok && h.prefsLocked() != before {
		h.slow = 0 // try again with the full frame rate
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

// lower returns the smaller value, 0 means unlimited.
func lower(a, b int) int {
	if a == 0 || (b != 0 && b < a) {
		return b
	}
	return a
}

func (h *Hub) netChangedLocked(text string) {
	h.log.Info(text, "step", h.net.step, "percent", netSteps[h.net.step].Percent)
	for c := range h.clients {
		c.SendText(h.netMsgLocked())
	}
	h.requestIDRLocked(idrNet)
}

// netMsgLocked tells the browser how far the quality is lowered because of the network.
func (h *Hub) netMsgLocked() []byte {
	b, _ := json.Marshal(map[string]any{"type": "net", "percent": netSteps[h.net.step].Percent})
	return b
}

// FullRate lifts the limit again; takes effect with the next encoder start.
func (h *Hub) FullRate() {
	h.mu.Lock()
	h.slow = 0
	h.mu.Unlock()
}

// nextIDRGap doubles the distance if the last request was not long ago.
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
	// Only start when the previous FFmpeg has ended: two captures of the same screen at once
	// put needless load on the graphics driver.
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

// run keeps the encoder alive until ctx ends. After an error it restarts quickly (changes of the monitor
// layout end ddagrab with ACCESS_LOST, after that it usually works at once); with repeated errors the
// pause grows up to 2 s.
func (h *Hub) run(ctx context.Context) {
	delay := 100 * time.Millisecond
	for {
		start := time.Now()
		h.mu.Lock()
		step := netSteps[h.net.step]
		lim := Limits{Prefs: h.prefsLocked(), SlowFPS: slowFPS[h.slow], Percent: step.Percent, Small: step.Small, NetFPS: step.FPS}
		lim.Full = lim.Full && !step.Sub
		h.mu.Unlock()
		h.log.Info("encoder starting", "444", lim.Full, "mbit", lim.Mbit, "fps", lim.FPS, "lowered", lim.SlowFPS, "percent", lim.Percent)
		err := h.runner(ctx, lim, h.onPacket)
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) > 10*time.Second {
			delay = 100 * time.Millisecond // ran for a while: a one-off error
		}
		h.log.Error("encoder error, restarting", "in", delay, "err", err)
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
			h.log.Error("sequence header", "err", err)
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
	var stalled []*Client
	for c := range h.clients {
		if c.Push(f) && !c.Passive {
			stalled = append(stalled, c)
		}
	}
	now := time.Now()
	switch {
	case h.browserBoundLocked(stalled):
		// The network is fast, the browser does not read: lowering the bitrate would not help and the indicator would
		// blame the network. The browser lowers its own load (4:2:0, then the frame rate) when it gets "busy".
		h.log.Info("browser does not keep up on a fast network", "rtt", stalled[0].RTT(), "444", h.cfgFull, "fps_step", h.slow)
		for _, c := range stalled {
			c.SendText(busyMsg)
		}
		h.requestIDRLocked("client buffer full, frames dropped")
	case len(stalled) > 0 && h.net.congested(now):
		h.idrGap = 0 // at most len(netSteps)-1 times: switch without a long wait
		h.netChangedLocked("network too slow, quality lowered")
	case len(stalled) > 0:
		h.requestIDRLocked("client buffer full, frames dropped")
	case h.idrTimer == nil && len(h.clients) > 0 && h.net.sent(now, len(msg)):
		h.netChangedLocked("network calm, quality raised")
	}
	h.mu.Unlock()
}

// Pause ends the encoder and waits until FFmpeg is gone. Needed before every change of the monitor layout, so
// that no monitor disappears while it is being captured. Call Resume afterwards.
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

// Resume starts the encoder again if there are still clients.
func (h *Hub) Resume() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.paused = false
	if len(h.clients) > 0 && !h.running {
		h.startLocked()
	}
}

// Stalled reports whether clients have been waiting for pictures in vain for longer than d.
func (h *Hub) Stalled(d time.Duration) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.clients) > 0 && time.Since(h.lastPkt) > d
}

// Stop ends the encoder (when shutting down).
func (h *Hub) Stop() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.running {
		h.cancel()
		h.running = false
	}
}

// Drop ends the encoder and forgets all clients (the caller disconnects them).
func (h *Hub) Drop() {
	h.mu.Lock()
	clear(h.clients)
	h.mu.Unlock()
	h.Stop()
}

// SendText sends a control message to all clients.
func (h *Hub) SendText(b []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients {
		c.SendText(b)
	}
}

// localRTT: below this round trip the connection is a LAN; a full send buffer then comes from the browser.
const localRTT = 10 * time.Millisecond

var busyMsg, _ = json.Marshal(map[string]string{"type": "busy"})

// browserBoundLocked reports whether the stalled clients are on a fast network and the browser can still lower its
// load (full colour or frame rate). Otherwise the network steps apply as before.
func (h *Hub) browserBoundLocked(stalled []*Client) bool {
	if len(stalled) == 0 || !h.cfgFull && h.slow >= len(slowFPS)-1 {
		return false
	}
	for _, c := range stalled {
		if r := c.RTT(); r <= 0 || r >= localRTT {
			return false
		}
	}
	return true
}
