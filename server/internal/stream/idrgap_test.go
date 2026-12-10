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
			t.Fatalf("Abstand %v, erwartet %v ms", gap, int(want))
		}
	}
	if gap = nextIDRGap(gap, idrCalm+time.Second); gap != minIDRInterval {
		t.Fatalf("nach Ruhe %v, erwartet %v", gap, minIDRInterval)
	}
}

// Pause muss warten, bis der Encoder wirklich beendet ist, und nie dürfen zwei gleichzeitig laufen.
func TestPauseAndNoOverlap(t *testing.T) {
	var active, starts atomic.Int32
	h := NewHub(slog.New(slog.DiscardHandler), func(ctx context.Context, _ Limits, _ func(capture.Packet)) error {
		if active.Add(1) > 1 {
			t.Error("zwei Encoder gleichzeitig")
		}
		starts.Add(1)
		<-ctx.Done()
		time.Sleep(50 * time.Millisecond) // FFmpeg braucht einen Moment zum Beenden
		active.Add(-1)
		return ctx.Err()
	})
	c := NewClient()
	h.Add(c)
	time.Sleep(20 * time.Millisecond)
	h.mu.Lock() // IDR-Neustart nachstellen
	h.cancel()
	h.startLocked()
	h.mu.Unlock()
	time.Sleep(100 * time.Millisecond)
	h.Pause()
	if active.Load() != 0 {
		t.Fatal("nach Pause läuft noch ein Encoder")
	}
	h.Resume()
	time.Sleep(20 * time.Millisecond)
	if active.Load() != 1 || starts.Load() != 3 {
		t.Fatalf("nach Resume aktiv=%d starts=%d", active.Load(), starts.Load())
	}
	h.Remove(c)
	h.Pause()
	h.Resume()
	if active.Load() != 0 {
		t.Fatal("ohne Clients darf Resume nicht starten")
	}
}

// Ein überlasteter Browser senkt die Bildrate stufenweise, danach bleibt es bei der niedrigsten Stufe.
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
		h.Overloaded() // zweite Meldung während des Wartens darf keine Stufe kosten
		time.Sleep(minIDRInterval + 100*time.Millisecond)
		if got := last.Load(); got != want {
			t.Fatalf("Bildrate %d, erwartet %d", got, want)
		}
	}
}

// Mehrere Clients teilen sich einen Encoder: Es gilt der sparsamste Wunsch.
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
			t.Fatalf("%s: %+v starts=%d, erwartet %+v und %d", step, last.Load(), starts.Load(), want, n)
		}
	}
	a, b := NewClient(), NewClient()
	h.SetPrefs(a, Prefs{Full: true, Mbit: 30})
	h.Add(a)
	check("ein Client", Prefs{Full: true, Mbit: 30}, 1)
	h.Add(b)
	check("zweiter ohne 4:4:4", Prefs{Mbit: 30}, 2)
	h.SetPrefs(b, Prefs{Full: true, FPS: 30})
	check("zweiter kann es doch", Prefs{Full: true, Mbit: 30, FPS: 30}, 3)
	h.SetPrefs(b, Prefs{Full: true, Mbit: 50, FPS: 30})
	check("wirkungslose Änderung", Prefs{Full: true, Mbit: 30, FPS: 30}, 3)
	h.SetPrefs(a, Prefs{Mbit: 10})
	check("erster sparsamer", Prefs{Mbit: 10, FPS: 30}, 4)
	h.Remove(b)
	check("zweiter weg", Prefs{Mbit: 10}, 5)
}

// Ein pausierter Client (Tab im Hintergrund) darf nicht als "keine Bilder" gelten und beginnt danach mit einem Keyframe.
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
		t.Error("wartender Client ohne Bilder nicht erkannt")
	}
	h.Remove(c)
	c.WantKey()
	if h.Stalled(0) {
		t.Error("pausierter Client gilt als wartend")
	}
	h.Add(c)
	if h.Stalled(time.Second) {
		t.Error("gleich nach der Rückkehr schon als wartend gewertet")
	}
	c.Push(&Frame{})
	if c.Push(&Frame{Key: true}); len(c.queue) != 1 || !c.queue[0].Key {
		t.Errorf("Warteschlange %v, erwartet nur den Keyframe", len(c.queue))
	}
	h.Remove(c)
	h.Stop()
}
