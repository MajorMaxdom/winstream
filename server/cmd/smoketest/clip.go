package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
)

// runClip prüft die Zwischenablage Ende zu Ende: setzen und die Meldung des Servers abwarten.
// Meldet keinen Bildschirm an, stört also laufende Nutzer nicht. Überschreibt die Windows-Zwischenablage.
func runClip(url string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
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
		fmt.Printf("Text OK (%d ms)\n", time.Since(t0).Milliseconds())
		return clipImage(ctx, client, conn, url)
	}
}

// clipImage schickt ein Bild in Screenshotgröße per HTTP, wartet auf die Meldung und holt es wieder ab.
func clipImage(ctx context.Context, client *http.Client, conn *websocket.Conn, url string) error {
	img := image.NewNRGBA(image.Rect(0, 0, 2560, 1440))
	for y := range 1440 {
		for x := range 2560 {
			img.SetNRGBA(x, y, color.NRGBA{uint8(x), uint8(y), uint8(x * y >> 6), 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return err
	}
	base, _, _ := strings.Cut(strings.Replace(url, "ws", "http", 1), "/ws")
	do := func(method, path string, body io.Reader) ([]byte, int, error) {
		req, err := http.NewRequestWithContext(ctx, method, base+path, body)
		if err != nil {
			return nil, 0, err
		}
		req.Header = authHeader()
		res, err := client.Do(req)
		if err != nil {
			return nil, 0, err
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		return b, res.StatusCode, err
	}
	t0 := time.Now()
	size := buf.Len()
	if _, code, err := do("POST", "/clip", &buf); err != nil || code != http.StatusNoContent {
		return fmt.Errorf("Bild senden: %d %w", code, err)
	}
	sent := time.Since(t0)
	for {
		_, b, err := conn.Read(ctx)
		if err != nil {
			return fmt.Errorf("keine Meldung des Bildes: %w", err)
		}
		var m struct {
			Type  string
			Image uint32
		}
		if json.Unmarshal(b, &m) != nil || m.Type != "clip" || m.Image == 0 {
			continue
		}
		t1 := time.Now()
		b, code, err := do("GET", fmt.Sprintf("/clip?seq=%d", m.Image), nil)
		if err != nil || code != http.StatusOK {
			return fmt.Errorf("Bild holen: %d %w", code, err)
		}
		fetched := time.Since(t1)
		got, err := png.Decode(bytes.NewReader(b))
		if err != nil || got.Bounds() != img.Bounds() {
			return fmt.Errorf("Bild kommt verändert zurück: %v", err)
		}
		for y := range 1440 {
			for x := range 2560 {
				if c := color.NRGBAModel.Convert(got.At(x, y)); c != img.NRGBAAt(x, y) {
					return fmt.Errorf("Pixel %d,%d: %v statt %v", x, y, c, img.NRGBAAt(x, y))
				}
			}
		}
		_, code, _ = do("GET", fmt.Sprintf("/clip?seq=%d", m.Image+1), nil)
		_, bad, _ := do("POST", "/clip", strings.NewReader("kein Bild"))
		if code != http.StatusNotFound || bad != http.StatusUnsupportedMediaType {
			return fmt.Errorf("Fehlerfälle: %d, %d", code, bad)
		}
		fmt.Printf("Bild OK (%.1f MB, setzen %d ms, holen %d ms)\n", float64(size)/1e6, sent.Milliseconds(), fetched.Milliseconds())
		return nil
	}
}
