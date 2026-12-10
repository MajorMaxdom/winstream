package main

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/coder/websocket"
)

var sizeZoom int

// checkFree aborts if somebody is already using the screen: the test would change their resolution.
// The first message of the server is always "hello".
func checkFree(ctx context.Context, conn *websocket.Conn) error {
	_, b, err := conn.Read(ctx)
	if err != nil {
		return err
	}
	var m struct {
		Type  string
		Users int
	}
	if err := json.Unmarshal(b, &m); err != nil || m.Type != "hello" {
		return fmt.Errorf("expected hello, got %.80q", b)
	}
	if m.Users > 0 {
		return fmt.Errorf("the screen is in use by %d client(s), test aborted", m.Users)
	}
	return nil
}
