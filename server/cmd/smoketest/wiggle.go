package main

import (
	"context"
	"encoding/json"
	"math"
	"time"

	"github.com/coder/websocket"
)

var wiggle bool

// wiggleMouse moves the mouse in a circle around the centre of the picture, like a user with a 125 Hz mouse.
func wiggleMouse(ctx context.Context, conn *websocket.Conn) {
	t := time.NewTicker(8 * time.Millisecond)
	defer t.Stop()
	start := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			a := now.Sub(start).Seconds() * 2 * math.Pi / 2 // one turn in 2 s
			b, _ := json.Marshal(map[string]any{"type": "mabs", "x": 0.5 + 0.2*math.Cos(a), "y": 0.5 + 0.2*math.Sin(a)})
			if conn.Write(ctx, websocket.MessageText, b) != nil {
				return
			}
		}
	}
}

func kb(v []int) []int {
	out := make([]int, len(v))
	for i, x := range v {
		out[i] = x / 1024
	}
	return out
}
