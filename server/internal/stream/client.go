package stream

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

// MaxQueue limits the pending frames per client (~65 ms at 60 fps).
// A small buffer absorbs short TCP hiccups. Without it every hiccup would cause an IDR, and an IDR costs
// ~350 ms of still picture because the encoder restarts. When the buffer is full, everything is dropped
// until the next keyframe: the latency stays limited.
const MaxQueue = 4

type Client struct {
	mu       sync.Mutex
	queue    []*Frame
	texts    [][]byte
	audio    []*Frame
	pos      []byte // last pointer position, older ones are worthless
	needKey  bool
	idrAsked bool
	prefs    Prefs // protected by Hub.mu
	notify   chan struct{}

	// Passive clients (view-only guests) must not affect the others: if they cannot keep up, they wait for the next
	// regular keyframe instead of forcing an encoder restart or lower quality.
	Passive bool

	Sent, Dropped uint64

	rttUs atomic.Int64 // shortest round trip the browser measured lately (its pings), 0 = unknown
}

// SetRTT stores the shortest round trip the browser reports (milliseconds).
func (c *Client) SetRTT(ms float64) {
	if ms > 0 && ms < 60_000 {
		c.rttUs.Store(int64(ms * 1000))
	}
}

// RTT returns the shortest round trip the browser reported, 0 = unknown.
func (c *Client) RTT() time.Duration { return time.Duration(c.rttUs.Load()) * time.Microsecond }

func NewClient() *Client {
	// New clients start with a keyframe; Hub.Add requests the IDR itself.
	return &Client{needKey: true, idrAsked: true, notify: make(chan struct{}, 1)}
}

func (c *Client) signal() {
	select {
	case c.notify <- struct{}{}:
	default:
	}
}

// Counts returns the number of sent and dropped pictures.
func (c *Client) Counts() (sent, dropped uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Sent, c.Dropped
}

// Push hands over a frame. Returns true if the client has lost frames and needs an IDR.
func (c *Client) Push(f *Frame) (needIDR bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.needKey && !f.Key {
		return false
	}
	if f.Key && len(c.queue) > 0 {
		// A keyframe makes everything older superfluous: clear the backlog.
		c.Dropped += uint64(len(c.queue))
		c.queue = c.queue[:0]
	}
	if len(c.queue) >= MaxQueue {
		c.Dropped += uint64(len(c.queue)) + 1
		c.queue = c.queue[:0]
		c.needKey = true
		needIDR = !c.idrAsked
		c.idrAsked = true
		return needIDR
	}
	c.queue = append(c.queue, f)
	c.needKey = false
	c.idrAsked = false
	c.signal()
	return false
}

// WantKey drops everything until the next keyframe (for example after a decoder error in the browser).
func (c *Client) WantKey() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.queue = c.queue[:0]
	c.needKey = true
	c.idrAsked = true
}

// SendText queues a control message; these are never dropped.
func (c *Client) SendText(b []byte) {
	c.mu.Lock()
	c.texts = append(c.texts, b)
	c.mu.Unlock()
	c.signal()
}

// SetPos sends the position of the mouse pointer; one that has not been sent yet is replaced.
func (c *Client) SetPos(b []byte) {
	c.mu.Lock()
	c.pos = b
	c.mu.Unlock()
	c.signal()
}

// MaxAudio limits the pending sound packets (10 ms each).
const MaxAudio = 30

// PushAudio queues a sound packet. Sound goes before picture; in a backlog the oldest sound is dropped.
func (c *Client) PushAudio(msg []byte) {
	c.mu.Lock()
	if len(c.audio) >= MaxAudio {
		c.audio = c.audio[1:]
	}
	c.audio = append(c.audio, &Frame{Msg: msg})
	c.mu.Unlock()
	c.signal()
}

// Next blocks until something is ready: a text message, otherwise a sound packet or a picture.
func (c *Client) Next(ctx context.Context) (text []byte, frame *Frame, err error) {
	for {
		c.mu.Lock()
		if len(c.texts) > 0 {
			text = c.texts[0]
			c.texts = c.texts[1:]
			c.mu.Unlock()
			return text, nil, nil
		}
		if c.pos != nil {
			text, c.pos = c.pos, nil
			c.mu.Unlock()
			return text, nil, nil
		}
		if len(c.audio) > 0 {
			frame = c.audio[0]
			c.audio = c.audio[1:]
			c.mu.Unlock()
			return nil, frame, nil
		}
		if len(c.queue) > 0 {
			frame = c.queue[0]
			copy(c.queue, c.queue[1:])
			c.queue = c.queue[:len(c.queue)-1]
			c.Sent++
			c.mu.Unlock()
			return nil, frame, nil
		}
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-c.notify:
		}
	}
}
