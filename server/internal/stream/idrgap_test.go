package stream

import (
	"context"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"winstream/server/internal/capture"
)

func TestNextIDRGap(t *testing.T) {
	gap := time.Duration(0)
	for _, want := range []time.Duration{750, 1500, 3000, 6000, 12000, 12000} {
		if gap = nextIDRGap(gap, time.Second); gap != want*time.Millisecond {
			t.Fatalf("gap %v, want %v ms", gap, int(want))
		}
	}
	if gap = nextIDRGap(gap, idrCalm+time.Second); gap != minIDRInterval {
		t.Fatalf("after a calm period %v, want %v", gap, minIDRInterval)
	}
}

// Pause must wait until the encoder has really ended, and two must never run at the same time.
func TestPauseAndNoOverlap(t *testing.T) {
	var active, starts atomic.Int32
	h := NewHub(slog.New(slog.DiscardHandler), func(ctx context.Context, _ Limits, _ func(capture.Packet)) error {
		if active.Add(1) > 1 {
			t.Error("two encoders at the same time")
		}
		starts.Add(1)
		<-ctx.Done()
		time.Sleep(50 * time.Millisecond) // FFmpeg takes a moment to end
		active.Add(-1)
		return ctx.Err()
	})
	c := NewClient()
	h.Add(c)
	time.Sleep(20 * time.Millisecond)
	h.mu.Lock() // imitate an IDR restart
	h.cancel()
	h.startLocked()
	h.mu.Unlock()
	time.Sleep(100 * time.Millisecond)
	h.Pause()
	if active.Load() != 0 {
		t.Fatal("an encoder is still running after Pause")
	}
	h.Resume()
	time.Sleep(20 * time.Millisecond)
	if active.Load() != 1 || starts.Load() != 3 {
		t.Fatalf("after Resume active=%d starts=%d", active.Load(), starts.Load())
	}
	h.Remove(c)
	h.Pause()
	h.Resume()
	if active.Load() != 0 {
		t.Fatal("Resume must not start without clients")
	}
}

// An overloaded browser lowers the frame rate step by step, then it stays at the lowest step.
func TestOverloaded(t *testing.T) {
	var last atomic.Int32
	h := NewHub(slog.New(slog.DiscardHandler), func(ctx context.Context, lim Limits, _ func(capture.Packet)) error {
		last.Store(int32(lim.SlowFPS))
		<-ctx.Done()
		return ctx.Err()
	})
	c := NewClient()
	h.Add(c)
	defer h.Stop()
	for _, want := range []int32{30, 20, 20} {
		h.Overloaded()
		h.Overloaded() // a second report while waiting must not cost a step
		time.Sleep(minIDRInterval + 100*time.Millisecond)
		if got := last.Load(); got != want {
			t.Fatalf("frame rate %d, want %d", got, want)
		}
	}
}

// Several clients share one encoder: the most modest wish applies.
func TestPrefs(t *testing.T) {
	var last atomic.Value
	var starts atomic.Int32
	h := NewHub(slog.New(slog.DiscardHandler), func(ctx context.Context, lim Limits, _ func(capture.Packet)) error {
		last.Store(lim.Prefs)
		starts.Add(1)
		<-ctx.Done()
		return ctx.Err()
	})
	defer h.Stop()
	check := func(step string, want Prefs, n int32) {
		t.Helper()
		time.Sleep(minIDRInterval + 100*time.Millisecond)
		if last.Load() != want || starts.Load() != n {
			t.Fatalf("%s: %+v starts=%d, want %+v and %d", step, last.Load(), starts.Load(), want, n)
		}
	}
	a, b := NewClient(), NewClient()
	h.SetPrefs(a, Prefs{Full: true, Mbit: 30})
	h.Add(a)
	check("one client", Prefs{Full: true, Mbit: 30}, 1)
	h.Add(b)
	check("second one without 4:4:4", Prefs{Mbit: 30}, 2)
	h.SetPrefs(b, Prefs{Full: true, FPS: 30})
	check("second one can do it after all", Prefs{Full: true, Mbit: 30, FPS: 30}, 3)
	h.SetPrefs(b, Prefs{Full: true, Mbit: 50, FPS: 30})
	check("change without effect", Prefs{Full: true, Mbit: 30, FPS: 30}, 3)
	h.SetPrefs(a, Prefs{Mbit: 10})
	check("first more economical", Prefs{Mbit: 10, FPS: 30}, 4)
	h.Remove(b)
	check("second gone", Prefs{Mbit: 10}, 5)
}

// A paused client (tab in the background) must not count as "no pictures" and starts with a keyframe afterwards.
func TestPausedClient(t *testing.T) {
	h := NewHub(slog.New(slog.DiscardHandler), func(ctx context.Context, _ Limits, _ func(capture.Packet)) error {
		<-ctx.Done()
		return ctx.Err()
	})
	c := NewClient()
	h.Add(c)
	c.Push(&Frame{Key: true})
	c.Push(&Frame{})
	time.Sleep(20 * time.Millisecond)
	if !h.Stalled(10 * time.Millisecond) {
		t.Error("waiting client without pictures not detected")
	}
	h.Remove(c)
	c.WantKey()
	if h.Stalled(0) {
		t.Error("paused client counts as waiting")
	}
	h.Add(c)
	if h.Stalled(time.Second) {
		t.Error("counts as waiting right after coming back")
	}
	c.Push(&Frame{})
	if c.Push(&Frame{Key: true}); len(c.queue) != 1 || !c.queue[0].Key {
		t.Errorf("queue %v, want only the keyframe", len(c.queue))
	}
	h.Remove(c)
	h.Stop()
}
