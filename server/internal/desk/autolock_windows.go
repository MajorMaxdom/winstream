package desk

import (
	"context"
	"log/slog"
	"time"
)

// AutoLeave leaves the desktop when nobody has used it for a while, neither through winstream nor at the monitors.
type AutoLeave struct {
	Log   *slog.Logger
	After time.Duration
	Busy  func() bool // somebody is connected, or a recording is running

	free time.Time // since when nobody has been there
}

func (a *AutoLeave) Run(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if a.due(time.Now(), !Attached() || a.Busy(), idle()) {
			a.Log.Info("nobody is there, leaving the desktop", "after", a.After)
			if err := Leave(); err != nil {
				a.Log.Warn("leave the desktop", "err", err)
			}
		}
	}
}

func (a *AutoLeave) due(now time.Time, busy bool, idle time.Duration) bool {
	if busy || a.free.IsZero() {
		a.free = now
	}
	if now.Sub(a.free) < a.After || idle < a.After {
		return false
	}
	a.free = now // do not try again every 5 s if it fails
	return true
}
