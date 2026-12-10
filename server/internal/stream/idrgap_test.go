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
	h := NewHub(slog.New(slog.DiscardHandler), func(ctx context.Context, _ int, _ func(capture.Packet)) error {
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
	h := NewHub(slog.New(slog.DiscardHandler), func(ctx context.Context, fps int, _ func(capture.Packet)) error {
		last.Store(int32(fps))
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
