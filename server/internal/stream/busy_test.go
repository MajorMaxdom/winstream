package stream

import (
	"context"
	"log/slog"
	"strings"
	"testing"

	"winstream/server/internal/capture"
)

// A full send buffer on a fast network is the browser's fault: it gets "busy" and the bitrate stays. On a slow
// network the quality steps apply as before.
func TestBusyOnFastNetwork(t *testing.T) {
	for _, tc := range []struct {
		name     string
		rttMs    float64
		wantBusy bool
		wantStep int
	}{
		{"LAN", 1, true, 0},
		{"internet", 40, false, 1},
		{"unknown", 0, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHub(slog.New(slog.DiscardHandler), func(ctx context.Context, _ Limits, _ func(capture.Packet)) error {
				<-ctx.Done()
				return ctx.Err()
			})
			c := NewClient() // never reads: the queue runs full
			c.SetRTT(tc.rttMs)
			h.Add(c)
			defer h.Stop()
			h.mu.Lock()
			h.cfgFull = true
			h.mu.Unlock()
			for range 2 { // two backlogs in a row: on a slow network that lowers the step
				h.onPacket(capture.Packet{Key: true, Data: []byte{1}})
				for range MaxQueue + 1 {
					h.onPacket(capture.Packet{Data: []byte{2}})
				}
			}
			busy := false
			c.mu.Lock()
			for _, b := range c.texts {
				busy = busy || strings.Contains(string(b), `"busy"`)
			}
			c.mu.Unlock()
			h.mu.Lock()
			step := h.net.step
			h.mu.Unlock()
			if busy != tc.wantBusy || step != tc.wantStep {
				t.Fatalf("busy %v step %d, want busy %v step %d", busy, step, tc.wantBusy, tc.wantStep)
			}
		})
	}
}
