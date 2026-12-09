package input

import (
	"math"
	"sync"
	"time"

	"winstream/server/internal/display"
)

// Injector erzeugt Eingabeereignisse im System.
type Injector interface {
	MoveAbs(x, y int32) error // Pixel im virtuellen Desktop
	MoveRel(dx, dy int32) error
	Button(b int, down bool) error
	Wheel(dx, dy int32) error // Einheiten von WHEEL_DELTA/120; positiv = hoch bzw. rechts
	Key(k Key, down bool) error
}

// Msg ist eine Eingabenachricht des Browsers (JSON).
type Msg struct {
	Type string  `json:"type"`
	X    float64 `json:"x"`  // mabs: 0..1 im Bild
	Y    float64 `json:"y"`  //
	DX   float64 `json:"dx"` // mrel: Pixel; wheel: 120 = eine Raste
	DY   float64 `json:"dy"`
	B    int     `json:"b"`
	Down bool    `json:"down"`
	Code string  `json:"code"` // KeyboardEvent.code
}

// Session gehört zu einer Verbindung. Sie merkt sich gedrückte Tasten und lässt sie beim
// Trennen oder auf Anforderung los, damit keine Taste "hängen" bleibt.
type Session struct {
	inj    Injector
	rectFn func() (display.Rect, error)

	mu       sync.Mutex
	keys     map[string]Key
	buttons  [5]bool
	rect     display.Rect
	rectAt   time.Time
	wheelRem [2]float64
}

func NewSession(inj Injector, rectFn func() (display.Rect, error)) *Session {
	return &Session{inj: inj, rectFn: rectFn, keys: map[string]Key{}}
}

// IsInput meldet, ob ein Nachrichtentyp eine Eingabe ist.
func IsInput(typ string) bool {
	switch typ {
	case "mabs", "mrel", "mbtn", "wheel", "key", "reset":
		return true
	}
	return false
}

const rectTTL = time.Second

// Handle verarbeitet eine Eingabenachricht.
func (s *Session) Handle(m Msg) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch m.Type {
	case "mabs":
		r, err := s.outputRect()
		if err != nil {
			return err
		}
		x := r.Left + int32(math.Round(clamp01(m.X)*float64(r.W()-1)))
		y := r.Top + int32(math.Round(clamp01(m.Y)*float64(r.H()-1)))
		return s.inj.MoveAbs(x, y)
	case "mrel":
		return s.inj.MoveRel(int32(math.Round(m.DX)), int32(math.Round(m.DY)))
	case "mbtn":
		if m.B < 0 || m.B >= len(s.buttons) {
			return nil
		}
		s.buttons[m.B] = m.Down
		return s.inj.Button(m.B, m.Down)
	case "wheel":
		dx, dy := s.wheel(0, m.DX), s.wheel(1, m.DY)
		if dx == 0 && dy == 0 {
			return nil
		}
		return s.inj.Wheel(dx, dy)
	case "key":
		k, ok := Lookup(m.Code)
		if !ok {
			return nil
		}
		if m.Down {
			s.keys[m.Code] = k
		} else {
			delete(s.keys, m.Code)
		}
		return s.inj.Key(k, m.Down)
	case "reset":
		s.releaseLocked()
	}
	return nil
}

// wheel sammelt Bruchteile (Touchpads, hochauflösende Räder) und gibt ganze Einheiten weiter.
func (s *Session) wheel(axis int, v float64) int32 {
	s.wheelRem[axis] += v
	whole := math.Trunc(s.wheelRem[axis])
	s.wheelRem[axis] -= whole
	return int32(whole)
}

func (s *Session) outputRect() (display.Rect, error) {
	if time.Since(s.rectAt) < rectTTL {
		return s.rect, nil
	}
	r, err := s.rectFn()
	if err != nil {
		return r, err
	}
	s.rect, s.rectAt = r, time.Now()
	return r, nil
}

// Release lässt alle gedrückten Tasten und Maustasten los.
func (s *Session) Release() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.releaseLocked()
}

func (s *Session) releaseLocked() {
	for code, k := range s.keys {
		_ = s.inj.Key(k, false)
		delete(s.keys, code)
	}
	for b, down := range s.buttons {
		if down {
			_ = s.inj.Button(b, false)
			s.buttons[b] = false
		}
	}
}

func clamp01(v float64) float64 {
	if math.IsNaN(v) {
		return 0
	}
	return math.Max(0, math.Min(1, v))
}
