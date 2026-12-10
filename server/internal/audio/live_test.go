package audio

import (
	"context"
	"os"
	"testing"
	"time"
)

// Nimmt 4 s lang auf, was Windows gerade spielt (nur mit WINSTREAM_AUDIO=1, es muss etwas laufen).
func TestLiveCapture(t *testing.T) {
	if os.Getenv("WINSTREAM_AUDIO") == "" {
		t.Skip("nur mit WINSTREAM_AUDIO=1")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	bytes, peak := 0, 0
	err := capture(ctx, func(id string) { t.Log("Gerät", id) }, func(p []byte) error {
		bytes += len(p)
		for i := 0; i+1 < len(p); i += 2 {
			peak = max(peak, int(int16(uint16(p[i])|uint16(p[i+1])<<8)))
		}
		return nil
	})
	t.Logf("%.2f s Ton, Spitze %d, Ende: %v", float64(bytes)/frameBytes/Rate, peak, err)
	if bytes == 0 || peak == 0 {
		t.Error("nichts aufgenommen")
	}
}
