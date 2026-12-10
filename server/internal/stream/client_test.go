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
		t.Fatal("no IDR expected, Hub.Add requests it")
	}
	if next(t, c) != nil {
		t.Fatal("delta before the first keyframe must not be sent")
	}
	k := &Frame{Key: true}
	c.Push(k)
	if next(t, c) != k {
		t.Fatal("expected a keyframe")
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
			t.Fatal("a short backlog must not cause an IDR")
		}
	}
	if next(t, c) != k {
		t.Fatal("order: keyframe first")
	}
	for _, d := range deltas {
		if next(t, c) != d {
			t.Fatal("expected deltas in order")
		}
	}
	if c.Dropped != 0 {
		t.Fatalf("expected nothing dropped, dropped=%d", c.Dropped)
	}
}

func TestClientDropsWhenQueueFull(t *testing.T) {
	c := NewClient()
	c.Push(&Frame{Key: true})
	for i := 0; i < MaxQueue-1; i++ {
		c.Push(&Frame{})
	}
	// Buffer full: the next frame drops everything and requests one IDR.
	if !c.Push(&Frame{}) {
		t.Fatal("expected an IDR request")
	}
	if c.Push(&Frame{}) {
		t.Fatal("request an IDR only once per loss")
	}
	if next(t, c) != nil {
		t.Fatal("only keyframes after a loss")
	}
	k := &Frame{Key: true}
	c.Push(k)
	if next(t, c) != k {
		t.Fatal("keyframe expected after a loss")
	}
	if c.Dropped != MaxQueue+1 {
		t.Fatalf("dropped=%d, want %d", c.Dropped, MaxQueue+1)
	}
	d := &Frame{}
	c.Push(d)
	if next(t, c) != d {
		t.Fatal("deltas are allowed again after a keyframe")
	}
}

func TestKeyframeFlushesBacklog(t *testing.T) {
	c := NewClient()
	c.Push(&Frame{Key: true})
	c.Push(&Frame{})
	k2 := &Frame{Key: true}
	if c.Push(k2) {
		t.Fatal("a keyframe replaces the backlog without an IDR")
	}
	if next(t, c) != k2 || next(t, c) != nil {
		t.Fatal("only the newest keyframe may be left")
	}
}

func TestTextsBeforeFrames(t *testing.T) {
	c := NewClient()
	c.Push(&Frame{Key: true})
	c.SendText([]byte("cfg"))
	txt, _, _ := c.Next(context.Background())
	if string(txt) != "cfg" {
		t.Fatal("text message first")
	}
}

// Sound goes before picture, and in a backlog the oldest sound is dropped.
func TestClientAudio(t *testing.T) {
	c := NewClient()
	k := &Frame{Key: true}
	c.Push(k)
	for i := range MaxAudio + 5 {
		c.PushAudio([]byte{byte(i)})
	}
	for i := range MaxAudio {
		if f := next(t, c); f == nil || len(f.Msg) != 1 || f.Msg[0] != byte(i+5) {
			t.Fatalf("packet %d: %+v", i, f)
		}
	}
	if next(t, c) != k {
		t.Fatal("then the picture")
	}
}
