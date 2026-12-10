package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
)

// runClip checks the clipboard end to end: set it and wait for the server's message.
// Does not attach to a screen, so it does not disturb current users. Overwrites the Windows clipboard.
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
	want := fmt.Sprintf("winstream test äöü€\n%d", time.Now().UnixNano())
	b, _ := json.Marshal(map[string]string{"type": "clip", "text": want})
	t0 := time.Now()
	if err := conn.Write(ctx, websocket.MessageText, b); err != nil {
		return err
	}
	for {
		_, b, err := conn.Read(ctx)
		if err != nil {
			return fmt.Errorf("no message about the clipboard: %w", err)
		}
		var m struct {
			Type, Text string
			Own        bool
		}
		if json.Unmarshal(b, &m) != nil || m.Type != "clip" {
			continue
		}
		if m.Text != want || !m.Own {
			return fmt.Errorf("unexpected content (own=%v, %d characters)", m.Own, len(m.Text))
		}
		fmt.Printf("Text OK (%d ms)\n", time.Since(t0).Milliseconds())
		return clipImage(ctx, client, conn, url)
	}
}

// clipImage sends an image of screenshot size over HTTP, waits for the message and fetches it again.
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
		if m, ok := body.(*multipartBody); ok {
			req.Header.Set("Content-Type", m.contentType)
		}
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
		return fmt.Errorf("send image: %d %w", code, err)
	}
	sent := time.Since(t0)
	for {
		_, b, err := conn.Read(ctx)
		if err != nil {
			return fmt.Errorf("no message about the image: %w", err)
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
			return fmt.Errorf("fetch image: %d %w", code, err)
		}
		fetched := time.Since(t1)
		got, err := png.Decode(bytes.NewReader(b))
		if err != nil || got.Bounds() != img.Bounds() {
			return fmt.Errorf("image comes back changed: %v", err)
		}
		for y := range 1440 {
			for x := range 2560 {
				if c := color.NRGBAModel.Convert(got.At(x, y)); c != img.NRGBAAt(x, y) {
					return fmt.Errorf("pixel %d,%d: %v instead of %v", x, y, c, img.NRGBAAt(x, y))
				}
			}
		}
		_, code, _ = do("GET", fmt.Sprintf("/clip?seq=%d", m.Image+1), nil)
		_, bad, _ := do("POST", "/clip", strings.NewReader("not an image"))
		if code != http.StatusNotFound || bad != http.StatusUnsupportedMediaType {
			return fmt.Errorf("error cases: %d, %d", code, bad)
		}
		fmt.Printf("image OK (%.1f MB, set %d ms, fetch %d ms)\n", float64(size)/1e6, sent.Milliseconds(), fetched.Milliseconds())
		return clipFiles(ctx, do, conn)
	}
}

type multipartBody struct {
	bytes.Buffer
	contentType string
}

// clipFiles sends two files, waits for the message and fetches them again as ZIP.
func clipFiles(ctx context.Context, do func(string, string, io.Reader) ([]byte, int, error), conn *websocket.Conn) error {
	want := map[string][]byte{"Übung 1.txt": []byte("one"), "groß.bin": bytes.Repeat([]byte("winstream"), 2_000_000)}
	body := &multipartBody{}
	mw := multipart.NewWriter(body)
	for name, b := range want {
		w, err := mw.CreateFormFile("f", name)
		if err != nil {
			return err
		}
		_, _ = w.Write(b)
	}
	_ = mw.Close()
	body.contentType = mw.FormDataContentType()
	t0 := time.Now()
	if b, code, err := do("POST", "/files", body); err != nil || code != http.StatusNoContent {
		return fmt.Errorf("send files: %d %s %w", code, b, err)
	}
	sent := time.Since(t0)
	for {
		_, b, err := conn.Read(ctx)
		if err != nil {
			return fmt.Errorf("no message about the files: %w", err)
		}
		var m struct {
			Type  string
			Files int
			Seq   uint32
		}
		if json.Unmarshal(b, &m) != nil || m.Type != "clip" || m.Files != 2 {
			continue
		}
		b, code, err := do("GET", fmt.Sprintf("/files?seq=%d", m.Seq), nil)
		if err != nil || code != http.StatusOK {
			return fmt.Errorf("fetch files: %d %w", code, err)
		}
		z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
		if err != nil {
			return err
		}
		for _, f := range z.File {
			r, err := f.Open()
			if err != nil {
				return err
			}
			got, err := io.ReadAll(r)
			if err != nil || !bytes.Equal(got, want[f.Name]) {
				return fmt.Errorf("%s comes back changed: %v", f.Name, err)
			}
			delete(want, f.Name)
		}
		if len(want) != 0 {
			return fmt.Errorf("%d file(s) missing in the ZIP", len(want))
		}
		if _, code, _ := do("GET", fmt.Sprintf("/files?seq=%d", m.Seq+1), nil); code != http.StatusNotFound {
			return fmt.Errorf("outdated number: %d", code)
		}
		fmt.Printf("files OK (18 MB, send %d ms)\n", sent.Milliseconds())
		return nil
	}
}
