package httpserver

import (
	"sync"
	"time"

	"winstream/server/internal/cursor"
	"winstream/server/internal/display"
	"winstream/server/internal/stream"
)

// cursorFollower gibt Form und (auf Wunsch) Position des Mauszeigers an einen Browser weiter.
type cursorFollower struct {
	rect func() (display.Rect, error)
	c    *stream.Client

	mu     sync.Mutex
	area   display.Rect
	have   bool
	x, y   int32
	cancel chan struct{} // != nil: Position gewünscht
}

func (f *cursorFollower) event(e cursor.Event) {
	if e.Shape != nil {
		f.c.SendText(jsonMsg(map[string]any{"type": "cursor", "png": e.Shape.PNG, "w": e.Shape.W, "h": e.Shape.H, "x": e.Shape.X, "y": e.Shape.Y}))
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.x, f.y = e.X, e.Y
	f.sendLocked()
}

func (f *cursorFollower) sendLocked() {
	if f.cancel == nil || !f.have {
		return
	}
	x, y := cursor.Rel(f.x, f.y, f.area)
	f.c.SetPos(jsonMsg(map[string]any{"type": "cpos", "x": x, "y": y}))
}

// set schaltet die Position ein oder aus. Die Lage des Bildschirms wird im Hintergrund nachgeführt, weil die Abfrage
// mehrere Millisekunden dauern kann.
func (f *cursorFollower) set(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if on == (f.cancel != nil) {
		return
	}
	if !on {
		close(f.cancel)
		f.cancel = nil
		return
	}
	stop := make(chan struct{})
	f.cancel = stop
	go func() {
		for {
			r, err := f.rect()
			f.mu.Lock()
			if err == nil && f.cancel == stop && (!f.have || r != f.area) {
				f.area, f.have = r, true
				f.sendLocked()
			}
			f.mu.Unlock()
			select {
			case <-stop:
				return
			case <-time.After(time.Second):
			}
		}
	}()
}
