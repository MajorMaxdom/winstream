package desk

import (
	"testing"
	"time"
)

func TestDue(t *testing.T) {
	a := &AutoLeave{After: time.Minute}
	t0 := time.Now()
	for i, c := range []struct {
		at   time.Duration
		busy bool
		idle time.Duration
		want bool
	}{
		{0, false, time.Hour, false}, // just started: first wait
		{50 * time.Second, false, time.Hour, false},
		{55 * time.Second, true, time.Hour, false}, // a browser connects and leaves again
		{100 * time.Second, false, time.Hour, false},
		{120 * time.Second, false, 10 * time.Second, false}, // somebody at the monitors
		{125 * time.Second, false, 61 * time.Second, true},
		{130 * time.Second, false, time.Hour, false},
	} {
		if got := a.due(t0.Add(c.at), c.busy, c.idle); got != c.want {
			t.Errorf("step %d: %v, want %v", i, got, c.want)
		}
	}
}

func TestState(t *testing.T) { // whatever the state is, the answers must fit together
	if Attached() && Abandoned() {
		t.Error("at the console and abandoned at the same time")
	}
	if d := idle(); d < 0 || d > 60*24*time.Hour {
		t.Errorf("idle %v", d)
	}
}
