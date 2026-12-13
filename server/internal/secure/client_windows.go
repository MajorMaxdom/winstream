package secure

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"winstream/server/internal/desk"
	"winstream/server/internal/input"
)

// Active reports whether the secure desktop has the input right now (UAC dialog, lock screen) at the console.
// winstream itself is not allowed to open it, so its name stays empty.
func Active() bool {
	return desk.Attached() && desk.InputDesktop() == ""
}

var ready struct {
	sync.Mutex
	at time.Time
	ok bool
}

// Ready reports whether the agent answers. The answer is kept for 2 s.
func Ready() bool {
	ready.Lock()
	defer ready.Unlock()
	if time.Since(ready.at) > 2*time.Second {
		c, err := dial()
		ready.ok, ready.at = err == nil, time.Now()
		if err == nil {
			c.Close()
		}
	}
	return ready.ok
}

func send(c conn, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = c.Write(append(b, '\n'))
	return err
}

// Open starts FFmpeg on the secure desktop and returns its output. Closing it ends FFmpeg.
func Open(ctx context.Context, exe string, args []string) (io.ReadCloser, error) {
	// The agent runs as SYSTEM and does not know the PATH of this user.
	if p, err := exec.LookPath(exe); err == nil {
		exe = p
	}
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	if p, err := filepath.Abs(exe); err == nil {
		exe = p
	}
	c, err := dial()
	if err != nil {
		return nil, errors.Join(errNoAgent, err)
	}
	if err := send(c, request{Op: "capture", Exe: exe, Args: args}); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

// Injector sends input to the agent while the secure desktop is active, otherwise to Local.
type Injector struct {
	Local input.Injector

	mu sync.Mutex
	c  conn
	r  *bufio.Reader
}

func (s *Injector) remote(k call) (reply, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for try := 0; try < 2; try++ { // the agent may have been restarted since the last call
		if s.r == nil {
			c, err := dial()
			if err != nil {
				return reply{}, errors.Join(errNoAgent, err)
			}
			if err := send(c, request{Op: "input"}); err != nil {
				c.Close()
				return reply{}, err
			}
			s.c, s.r = c, bufio.NewReader(c)
		}
		var rep reply
		err := send(s.c, k)
		if err == nil {
			var line []byte
			if line, err = s.r.ReadBytes('\n'); err == nil {
				err = json.Unmarshal(line, &rep)
			}
		}
		if err != nil {
			s.c.Close()
			s.r = nil
			continue
		}
		if rep.Err != "" {
			return rep, errors.New(rep.Err)
		}
		return rep, nil
	}
	return reply{}, errors.New("the secure desktop helper does not answer")
}

func (s *Injector) MoveAbs(x, y int32) error {
	if !Active() {
		return s.Local.MoveAbs(x, y)
	}
	_, err := s.remote(call{F: "move", X: x, Y: y})
	return err
}

func (s *Injector) CursorPos() (int32, int32) {
	if !Active() {
		return s.Local.CursorPos()
	}
	r, err := s.remote(call{F: "pos"})
	if err != nil {
		return s.Local.CursorPos() // wrong on the secure desktop, but nothing better is known
	}
	return r.X, r.Y
}

func (s *Injector) Button(b int, down bool) error {
	if !Active() {
		return s.Local.Button(b, down)
	}
	_, err := s.remote(call{F: "button", B: b, Down: down})
	return err
}

func (s *Injector) Wheel(dx, dy int32) error {
	if !Active() {
		return s.Local.Wheel(dx, dy)
	}
	_, err := s.remote(call{F: "wheel", X: dx, Y: dy})
	return err
}

func (s *Injector) Key(k input.Key, down bool) error {
	if !Active() {
		return s.Local.Key(k, down)
	}
	_, err := s.remote(call{F: "key", Key: k, Down: down})
	return err
}

func (s *Injector) Text(t string) error {
	if !Active() {
		return s.Local.Text(t)
	}
	_, err := s.remote(call{F: "text", Text: t})
	return err
}

var watch Injector // own connection, so that the pointer watcher does not wait for input

// CursorPos returns the pointer position on the secure desktop; ok is false if it is not active or the agent fails.
func CursorPos() (x, y int32, ok bool) {
	if !Active() {
		return 0, 0, false
	}
	r, err := watch.remote(call{F: "pos"})
	return r.X, r.Y, err == nil
}
