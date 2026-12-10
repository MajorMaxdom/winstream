package stream

import (
	"testing"
	"time"
)

func TestNetControl(t *testing.T) {
	now := time.Now()
	n := netControl{}
	after := func(d time.Duration) time.Time { now = now.Add(d); return now }
	// play lässt d lang Bilder laufen und liefert die Zeit bis zur ersten Anhebung (0 = keine).
	play := func(d time.Duration, perSec int) time.Duration {
		for t0 := now; now.Sub(t0) < d; {
			if n.sent(after(100*time.Millisecond), perSec/10) {
				return now.Sub(t0)
			}
		}
		return 0
	}
	const busy, still = 1_000_000, 10_000

	if n.congested(after(time.Hour)) || n.congested(after(5*time.Minute)) || n.step != 0 {
		t.Fatal("einzelne Aussetzer dürfen nichts ändern")
	}
	for want := 1; want <= 3; want++ {
		if !n.congested(after(time.Second)) || n.step != want {
			t.Fatalf("Stufe %d, erwartet %d", n.step, want)
		}
	}
	if n.congested(after(time.Second)) || n.step != 3 {
		t.Fatal("unter die letzte Stufe")
	}
	if d := play(time.Hour, still); d < netWait || d > netWait+2*time.Second || n.step != 2 {
		t.Fatalf("ruhiges Bild: angehoben nach %v auf Stufe %d", d, n.step)
	}
	if d := play(time.Hour, busy); d < 2*netWait || d > 2*netWait+2*time.Second || n.step != 1 {
		t.Fatalf("bewegtes Bild: angehoben nach %v auf Stufe %d", d, n.step)
	}
	// Anhebung war zu früh: schon der erste Stau senkt wieder, und der nächste Versuch kommt später.
	if !n.congested(after(3*time.Second)) || n.step != 2 {
		t.Fatal("Stau direkt nach dem Anheben muss sofort senken")
	}
	if d := play(time.Hour, still); d < 2*netWait {
		t.Fatalf("zweiter Versuch schon nach %v", d)
	}
	for range 10 {
		n.congested(after(time.Second))
		play(time.Hour, still)
	}
	if n.wait != netWaitMax {
		t.Fatalf("Wartezeit %v", n.wait)
	}
	n.step = 1
	n.congested(after(time.Hour))
	n.congested(after(time.Second))
	if n.wait != netWait || n.step != 2 {
		t.Fatalf("nach langer Ruhe: Wartezeit %v, Stufe %d", n.wait, n.step)
	}
}
