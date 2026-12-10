package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/coder/websocket"
)

// runClip prüft die Zwischenablage Ende zu Ende: setzen und die Meldung des Servers abwarten.
// Meldet keinen Bildschirm an, stört also laufende Nutzer nicht. Überschreibt die Windows-Zwischenablage.
func runClip(url string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	conn, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPClient: client, HTTPHeader: authHeader()})
	if err != nil {
		return err
	}
	defer conn.CloseNow()
	conn.SetReadLimit(16 << 20)
	want := fmt.Sprintf("winstream-Test äöü€\n%d", time.Now().UnixNano())
	b, _ := json.Marshal(map[string]string{"type": "clip", "text": want})
	t0 := time.Now()
	if err := conn.Write(ctx, websocket.MessageText, b); err != nil {
		return err
	}
	for {
		_, b, err := conn.Read(ctx)
		if err != nil {
			return fmt.Errorf("keine Meldung der Zwischenablage: %w", err)
		}
		var m struct {
			Type, Text string
			Own        bool
		}
		if json.Unmarshal(b, &m) != nil || m.Type != "clip" {
			continue
		}
		if m.Text != want || !m.Own {
			return fmt.Errorf("unerwarteter Inhalt (own=%v, %d Zeichen)", m.Own, len(m.Text))
		}
		fmt.Printf("Zwischenablage OK (%d ms)\n", time.Since(t0).Milliseconds())
		return nil
	}
}
