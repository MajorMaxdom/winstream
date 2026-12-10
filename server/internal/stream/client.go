package stream

import (
	"context"
	"sync"
)

// MaxQueue begrenzt die ausstehenden Frames pro Client (~65 ms bei 60 fps).
// Ein kleiner Puffer fängt kurze TCP-Hänger ab. Ohne ihn würde jeder Hänger einen IDR auslösen,
// und ein IDR kostet per Encoder-Neustart ~350 ms Standbild. Läuft der Puffer voll, wird alles verworfen
// und auf den nächsten Keyframe gewartet: Die Latenz bleibt nach oben begrenzt.
const MaxQueue = 4

type Client struct {
	mu       sync.Mutex
	queue    []*Frame
	texts    [][]byte
	audio    []*Frame
	pos      []byte // letzte Zeigerposition, ältere sind wertlos
	needKey  bool
	idrAsked bool
	prefs    Prefs // geschützt durch Hub.mu
	notify   chan struct{}

	// Passive clients (view-only guests) must not affect the others: if they cannot keep up, they wait for the next
	// regular keyframe instead of forcing an encoder restart or lower quality.
	Passive bool

	Sent, Dropped uint64
}

func NewClient() *Client {
	// Neue Clients starten mit einem Keyframe; den IDR fordert Hub.Add selbst an.
	return &Client{needKey: true, idrAsked: true, notify: make(chan struct{}, 1)}
}

func (c *Client) signal() {
	select {
	case c.notify <- struct{}{}:
	default:
	}
}

// Counts liefert die Zahl der gesendeten und verworfenen Bilder.
func (c *Client) Counts() (sent, dropped uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Sent, c.Dropped
}

// Push übergibt einen Frame. Rückgabe true: Der Client hat Frames verloren und braucht einen IDR.
func (c *Client) Push(f *Frame) (needIDR bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.needKey && !f.Key {
		return false
	}
	if f.Key && len(c.queue) > 0 {
		// Ein Keyframe macht alles Ältere überflüssig: Rückstand abbauen.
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

// WantKey verwirft alles bis zum nächsten Keyframe (z. B. nach Decoderfehler im Browser).
func (c *Client) WantKey() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.queue = c.queue[:0]
	c.needKey = true
	c.idrAsked = true
}

// SendText reiht eine Steuernachricht ein; diese werden nie verworfen.
func (c *Client) SendText(b []byte) {
	c.mu.Lock()
	c.texts = append(c.texts, b)
	c.mu.Unlock()
	c.signal()
}

// SetPos schickt die Position des Mauszeigers; eine noch nicht verschickte wird ersetzt.
func (c *Client) SetPos(b []byte) {
	c.mu.Lock()
	c.pos = b
	c.mu.Unlock()
	c.signal()
}

// MaxAudio begrenzt die ausstehenden Tonpakete (10 ms je Paket).
const MaxAudio = 30

// PushAudio reiht ein Tonpaket ein. Ton geht vor Bild; staut es sich, fällt der älteste Ton weg.
func (c *Client) PushAudio(msg []byte) {
	c.mu.Lock()
	if len(c.audio) >= MaxAudio {
		c.audio = c.audio[1:]
	}
	c.audio = append(c.audio, &Frame{Msg: msg})
	c.mu.Unlock()
	c.signal()
}

// Next blockiert, bis etwas bereitsteht: eine Textnachricht, sonst ein Tonpaket oder ein Bild.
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
