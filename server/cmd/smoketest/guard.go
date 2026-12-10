package main

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/coder/websocket"
)

var sizeZoom int

// checkFree bricht ab, wenn den Bildschirm schon jemand benutzt: Der Test würde ihm sonst die Auflösung ändern.
// Die erste Nachricht des Servers ist immer "hello".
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
		return fmt.Errorf("hello erwartet, bekam %.80q", b)
	}
	if m.Users > 0 {
		return fmt.Errorf("Bildschirm wird gerade von %d Client(s) benutzt, Test abgebrochen", m.Users)
	}
	return nil
}
