package input

import (
	"fmt"
	"testing"

	"winstream/server/internal/display"
)

type fakeInj struct {
	text string
	log  []string
	x, y int32
}

func (f *fakeInj) MoveAbs(x, y int32) error {
	f.x, f.y = x, y
	f.log = append(f.log, fmt.Sprintf("abs %d,%d", x, y))
	return nil
}
func (f *fakeInj) CursorPos() (int32, int32) { return f.x, f.y }
func (f *fakeInj) Button(b int, d bool) error {
	f.log = append(f.log, fmt.Sprintf("btn %d %v", b, d))
	return nil
}
func (f *fakeInj) Wheel(dx, dy int32) error {
	f.log = append(f.log, fmt.Sprintf("wheel %d,%d", dx, dy))
	return nil
}
func (f *fakeInj) Text(s string) error { f.text += s; return nil }
func (f *fakeInj) Key(k Key, d bool) error {
	f.log = append(f.log, fmt.Sprintf("key %02x %v", k.Scan, d))
	return nil
}

func newTestSession() (*Session, *fakeInj) {
	f := &fakeInj{}
	// Monitor 1920x1200 rechts neben einem 1280 breiten Bildschirm (wie in der VM).
	return NewSession(f, func() (display.Rect, error) { return display.Rect{Left: 1280, Top: 0, Right: 3200, Bottom: 1200}, nil }), f
}

func TestAbsoluteMapping(t *testing.T) {
	s, f := newTestSession()
	s.Handle(Msg{Type: "mabs", X: 0, Y: 0})
	s.Handle(Msg{Type: "mabs", X: 1, Y: 1})
	s.Handle(Msg{Type: "mabs", X: 0.5, Y: 0.5})
	s.Handle(Msg{Type: "mabs", X: -3, Y: 7}) // wird geklemmt
	want := []string{"abs 1280,0", "abs 3199,1199", "abs 2240,600", "abs 1280,1199"}
	if fmt.Sprint(f.log) != fmt.Sprint(want) {
		t.Fatalf("got %v, want %v", f.log, want)
	}
}

func TestRelativeOneToOneAndClamped(t *testing.T) {
	s, f := newTestSession()
	s.Handle(Msg{Type: "mabs", X: 0.5, Y: 0.5}) // 2240,600
	s.Handle(Msg{Type: "mrel", DX: 10, DY: -5})
	s.Handle(Msg{Type: "mrel", DX: 0.5, DY: 0}) // Bruchteil wird gesammelt
	s.Handle(Msg{Type: "mrel", DX: 0.5, DY: 0})
	s.Handle(Msg{Type: "mrel", DX: -5000, DY: 5000}) // an den Monitorrand geklemmt
	want := []string{"abs 2240,600", "abs 2250,595", "abs 2251,595", "abs 1280,1199"}
	if fmt.Sprint(f.log) != fmt.Sprint(want) {
		t.Fatalf("got %v, want %v", f.log, want)
	}
}

func TestReleaseOnReset(t *testing.T) {
	s, f := newTestSession()
	s.Handle(Msg{Type: "key", Code: "ShiftLeft", Down: true})
	s.Handle(Msg{Type: "mbtn", B: 0, Down: true})
	s.Handle(Msg{Type: "key", Code: "KeyA", Down: true})
	s.Handle(Msg{Type: "key", Code: "KeyA", Down: false})
	f.log = nil
	s.Release()
	want := map[string]bool{"key 2a false": true, "btn 0 false": true}
	if len(f.log) != 2 || !want[f.log[0]] || !want[f.log[1]] {
		t.Fatalf("got %v", f.log)
	}
	f.log = nil
	s.Release()
	if len(f.log) != 0 {
		t.Fatalf("zweites Release darf nichts senden: %v", f.log)
	}
}

func TestWheelAccumulates(t *testing.T) {
	s, f := newTestSession()
	s.Handle(Msg{Type: "wheel", DY: 50})
	s.Handle(Msg{Type: "wheel", DY: 50})
	s.Handle(Msg{Type: "wheel", DY: 50}) // ganze Einheiten gehen sofort raus
	if len(f.log) != 3 || f.log[0] != "wheel 0,50" {
		t.Fatalf("got %v", f.log)
	}
	f.log = nil
	s.Handle(Msg{Type: "wheel", DY: 0.4})
	s.Handle(Msg{Type: "wheel", DY: 0.4})
	s.Handle(Msg{Type: "wheel", DY: 0.4})
	if len(f.log) != 1 || f.log[0] != "wheel 0,1" {
		t.Fatalf("Bruchteile sammeln: %v", f.log)
	}
}

func TestUnknownKeyIgnored(t *testing.T) {
	s, f := newTestSession()
	if err := s.Handle(Msg{Type: "key", Code: "Unidentified", Down: true}); err != nil || len(f.log) != 0 {
		t.Fatalf("got %v %v", f.log, err)
	}
}
