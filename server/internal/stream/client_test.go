package stream

import (
	"context"
	"testing"
	"time"
)

func next(t *testing.T, c *Client) *Frame {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, f, err := c.Next(ctx)
	if err != nil {
		return nil
	}
	return f
}

func TestClientStartsWithKeyframe(t *testing.T) {
	c := NewClient()
	if c.Push(&Frame{Key: false}) {
		t.Fatal("kein IDR erwartet, Hub.Add fordert ihn an")
	}
	if next(t, c) != nil {
		t.Fatal("Delta vor erstem Keyframe darf nicht gesendet werden")
	}
	k := &Frame{Key: true}
	c.Push(k)
	if next(t, c) != k {
		t.Fatal("Keyframe erwartet")
	}
}

func TestClientBuffersShortStall(t *testing.T) {
	c := NewClient()
	k := &Frame{Key: true}
	c.Push(k)
	var deltas []*Frame
	for i := 0; i < MaxQueue-1; i++ {
		d := &Frame{}
		deltas = append(deltas, d)
		if c.Push(d) {
			t.Fatal("kurzer Stau darf keinen IDR auslösen")
		}
	}
	if next(t, c) != k {
		t.Fatal("Reihenfolge: zuerst Keyframe")
	}
	for _, d := range deltas {
		if next(t, c) != d {
			t.Fatal("Deltas in Reihenfolge erwartet")
		}
	}
	if c.Dropped != 0 {
		t.Fatalf("nichts verworfen erwartet, dropped=%d", c.Dropped)
	}
}

func TestClientDropsWhenQueueFull(t *testing.T) {
	c := NewClient()
	c.Push(&Frame{Key: true})
	for i := 0; i < MaxQueue-1; i++ {
		c.Push(&Frame{})
	}
	// Puffer voll: der nächste Frame verwirft alles und fordert einmal einen IDR an.
	if !c.Push(&Frame{}) {
		t.Fatal("IDR-Anforderung erwartet")
	}
	if c.Push(&Frame{}) {
		t.Fatal("IDR nur einmal pro Verlust anfordern")
	}
	if next(t, c) != nil {
		t.Fatal("nach Verlust nur Keyframes")
	}
	k := &Frame{Key: true}
	c.Push(k)
	if next(t, c) != k {
		t.Fatal("Keyframe nach Verlust erwartet")
	}
	if c.Dropped != MaxQueue+1 {
		t.Fatalf("dropped=%d, erwartet %d", c.Dropped, MaxQueue+1)
	}
	d := &Frame{}
	c.Push(d)
	if next(t, c) != d {
		t.Fatal("Deltas nach Keyframe wieder erlaubt")
	}
}

func TestKeyframeFlushesBacklog(t *testing.T) {
	c := NewClient()
	c.Push(&Frame{Key: true})
	c.Push(&Frame{})
	k2 := &Frame{Key: true}
	if c.Push(k2) {
		t.Fatal("Keyframe ersetzt Rückstand ohne IDR")
	}
	if next(t, c) != k2 || next(t, c) != nil {
		t.Fatal("nur der neueste Keyframe darf übrig sein")
	}
}

func TestTextsBeforeFrames(t *testing.T) {
	c := NewClient()
	c.Push(&Frame{Key: true})
	c.SendText([]byte("cfg"))
	txt, _, _ := c.Next(context.Background())
	if string(txt) != "cfg" {
		t.Fatal("Textnachricht zuerst")
	}
}

// Ton geht vor Bild, und bei Stau fällt der älteste Ton weg.
func TestClientAudio(t *testing.T) {
	c := NewClient()
	k := &Frame{Key: true}
	c.Push(k)
	for i := range MaxAudio + 5 {
		c.PushAudio([]byte{byte(i)})
	}
	for i := range MaxAudio {
		if f := next(t, c); f == nil || len(f.Msg) != 1 || f.Msg[0] != byte(i+5) {
			t.Fatalf("Paket %d: %+v", i, f)
		}
	}
	if next(t, c) != k {
		t.Fatal("danach das Bild")
	}
}
