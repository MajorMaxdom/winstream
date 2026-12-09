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

func TestClientDropsAndRequestsIDR(t *testing.T) {
	c := NewClient()
	c.Push(&Frame{Key: true})
	// Client liest nicht: zweiter Frame verdrängt den ersten -> Verlust, IDR nötig.
	if !c.Push(&Frame{Key: false}) {
		t.Fatal("IDR-Anforderung erwartet")
	}
	if c.Push(&Frame{Key: false}) {
		t.Fatal("IDR nur einmal pro Verlust anfordern")
	}
	if next(t, c) != nil {
		t.Fatal("nach Verlust nur Keyframes")
	}
	k := &Frame{Key: true}
	c.Push(k)
	if next(t, c) != k || c.Dropped != 1 {
		t.Fatalf("Keyframe nach Verlust erwartet, dropped=%d", c.Dropped)
	}
	d := &Frame{}
	c.Push(d)
	if next(t, c) != d {
		t.Fatal("Deltas nach Keyframe wieder erlaubt")
	}
}

func TestClientKeyReplacesPending(t *testing.T) {
	c := NewClient()
	c.Push(&Frame{Key: true})
	k2 := &Frame{Key: true}
	if c.Push(k2) {
		t.Fatal("Keyframe ersetzt ausstehenden Frame ohne IDR")
	}
	if next(t, c) != k2 {
		t.Fatal("neuester Keyframe erwartet")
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
