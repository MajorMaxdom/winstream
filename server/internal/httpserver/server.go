// Package httpserver liefert das Web-Frontend aus und bedient den WebSocket-Stream.
package httpserver

import (
	"context"
	"encoding/json"
	"io/fs"
	"log/slog"
	"net/http"
	"time"

	"github.com/coder/websocket"

	"winstream/server/internal/stream"
)

type Server struct {
	Log    *slog.Logger
	Hub    *stream.Hub
	Static fs.FS
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(s.Static))
	mux.HandleFunc("GET /ws", s.handleWS)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	return mux
}

const writeTimeout = 3 * time.Second

type clientMsg struct {
	Type string `json:"type"`
	T    int64  `json:"t"`
}

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		s.Log.Warn("WebSocket-Accept", "err", err)
		return
	}
	conn.SetReadLimit(64 << 10)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	start := time.Now()
	c := stream.NewClient()
	log := s.Log.With("remote", r.RemoteAddr)
	log.Info("Client verbunden")
	s.Hub.Add(c)
	defer func() {
		s.Hub.Remove(c)
		log.Info("Client getrennt", "dauer", time.Since(start).Round(time.Second), "gesendet", c.Sent, "verworfen", c.Dropped)
	}()

	// Lesen: Steuernachrichten vom Browser.
	go func() {
		defer cancel()
		for {
			typ, b, err := conn.Read(ctx)
			if err != nil {
				return
			}
			if typ != websocket.MessageText {
				continue
			}
			var m clientMsg
			if json.Unmarshal(b, &m) != nil {
				continue
			}
			switch m.Type {
			case "idr":
				c.WantKey()
				s.Hub.RequestIDR()
			case "ping":
				pong, _ := json.Marshal(map[string]any{"type": "pong", "t": m.T, "server": time.Now().UnixMicro()})
				c.SendText(pong)
			}
		}
	}()

	// Schreiben: Steuernachrichten und Frames, nie mehr als einer ausstehend.
	for {
		text, frame, err := c.Next(ctx)
		if err != nil {
			break
		}
		wctx, wcancel := context.WithTimeout(ctx, writeTimeout)
		if text != nil {
			err = conn.Write(wctx, websocket.MessageText, text)
		} else {
			err = conn.Write(wctx, websocket.MessageBinary, frame.Msg)
		}
		wcancel()
		if err != nil {
			log.Info("Schreibfehler", "err", err)
			break
		}
	}
	conn.Close(websocket.StatusNormalClosure, "")
}
