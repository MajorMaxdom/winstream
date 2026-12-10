// Package httpserver liefert das Web-Frontend aus und bedient den WebSocket-Stream.
package httpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/netip"
	"path/filepath"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"

	"winstream/server/internal/audio"
	"winstream/server/internal/auth"
	"winstream/server/internal/clipboard"
	"winstream/server/internal/cursor"
	"winstream/server/internal/display"
	"winstream/server/internal/health"
	"winstream/server/internal/input"
	"winstream/server/internal/record"
	"winstream/server/internal/screens"
	"winstream/server/internal/stream"
)

type Server struct {
	Log      *slog.Logger
	Screens  *screens.Manager
	Static   fs.FS
	NewInput func(rect func() (display.Rect, error)) *input.Session // nil = Eingabe aus
	Version  string
	Clip     *clipboard.Clipboard // nil = keine gemeinsame Zwischenablage
	Audio    *audio.Streamer      // nil = kein Ton
	Mic      *audio.Mic           // nil = no microphone
	Cursor   *cursor.Watcher
	Auth     *auth.Auth
	Health   func() health.Report
	Started  time.Time
	Recorder *record.Recorder
	Restart  func(target string) error // nil = not possible
	// TrustedProxies: nur von diesen Adressen gilt X-Forwarded-For.
	TrustedProxies []netip.Prefix

	viewers viewers
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	static := http.FileServerFS(s.Static)
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		// Eingebettete Dateien haben kein Änderungsdatum: ohne no-cache liefe nach Updates alter Code.
		w.Header().Set("Cache-Control", "no-cache")
		static.ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /login", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, s.Static, "login.html")
	})
	mux.HandleFunc("POST /login", s.Auth.Login)
	if s.Clip != nil {
		mux.HandleFunc("GET /clip", s.getClipImage)
		mux.HandleFunc("POST /clip", s.setClipImage)
		mux.HandleFunc("GET /files", s.getFiles)
		mux.HandleFunc("POST /files", s.setFiles)
	}
	mux.HandleFunc("GET /ws", s.handleWS)
	s.routes(mux)
	mux.HandleFunc("GET /healthz", s.handleHealth)
	// Fremde Webseiten dürfen weder anmelden (CrossOriginProtection) noch den WebSocket öffnen
	// (websocket.Accept prüft den Origin) noch winstream in einen Frame einbetten.
	h := http.NewCrossOriginProtection().Handler(mux)
	h = s.Auth.Middleware(h, "/login", "/login.js", "/style.css", "/healthz", "/view")
	h = realIP(h, s.TrustedProxies)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; connect-src 'self' ws: wss:; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		h.ServeHTTP(w, r)
	})
}

const writeTimeout = 3 * time.Second

// closeMode sagt dem Browser, dass die physischen Monitore ein- oder ausgeschaltet wurden.
const closeMode websocket.StatusCode = 4001

// msgMic is the first byte of a binary message with microphone sound (48 kHz, mono, 16 bit).
const msgMic = 1

type clientMsg struct {
	input.Msg
	T    int64   `json:"t"`
	W    int     `json:"w"` // "size": Fenstergröße des Clients
	H    int     `json:"h"`
	DPR  float64 `json:"dpr"`  // "size": devicePixelRatio des Clients
	Zoom int     `json:"zoom"` // "size": gewählte Skalierung in Prozent (0 = 100)
	Prefs
}

// Prefs sind die Einstellungen des Browsers in "size" und "settings".
type Prefs struct {
	Full bool `json:"full"`   // volle Farbauflösung (4:4:4)
	Mbit int  `json:"mbit"`   // 0 = wie konfiguriert
	FPS  int  `json:"fps"`    // 0 = wie konfiguriert
	Cur  bool `json:"cursor"` // zeichnet den Mauszeiger selbst
}

func (p Prefs) stream() stream.Prefs {
	limit := func(v, lo, hi int) int {
		if v <= 0 {
			return 0
		}
		return min(max(v, lo), hi)
	}
	return stream.Prefs{Full: p.Full, Cursor: p.Cur, Mbit: limit(p.Mbit, 1, 150), FPS: limit(p.FPS, 5, 240)}
}

func jsonMsg(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func jsonIndent(v any) []byte {
	b, _ := json.MarshalIndent(v, "", "  ")
	return b
}

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		s.Log.Warn("WebSocket-Accept", "err", err)
		return
	}
	conn.SetReadLimit(4 << 20) // Text aus der Zwischenablage (höchstens clipboard.MaxText Zeichen)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	start := time.Now()
	idx, _ := strconv.Atoi(r.URL.Query().Get("screen"))
	// A view-only guest: no input, no clipboard, no settings that would affect others.
	var share auth.Share
	guest := false
	if !s.Auth.Authorized(r) {
		if share, guest = s.Auth.Shares.FromRequest(r); !guest {
			_ = conn.Close(closeEnded, "This link is no longer valid")
			return
		}
		idx = share.Screen
	}
	c := stream.NewClient()
	c.Passive = guest
	log := s.Log.With("remote", r.RemoteAddr, "screen", idx)
	log.Info("Client verbunden")
	vw := newViewer(c, idx, r, start)
	vw.end = func(reason string) {
		_ = conn.Close(closeEnded, reason)
		cancel()
	}
	if guest {
		vw.share = share.ID
		t := time.AfterFunc(time.Until(share.Expires), func() { vw.end("This link has expired") })
		defer t.Stop()
	}
	remove := s.viewers.add(vw)
	defer func() {
		remove()
		if !guest { // nobody is at the desk any more: guests must not keep watching an unattended desktop
			time.AfterFunc(guestGrace, func() {
				if !s.viewers.hosted(idx) {
					s.viewers.close(func(v *viewer) bool { return v.share != "" && v.screen == idx }, "The host has left")
				}
			})
		}
	}()
	var in *input.Session
	if s.NewInput != nil && !guest {
		in = s.NewInput(func() (display.Rect, error) { return s.Screens.Rect(idx) })
		defer in.Release()
	}
	inputErrLogged := false
	measuring := false
	defer func() {
		if measuring {
			s.Screens.Measure(idx, false)
		}
	}()

	// Die Seite lädt sich neu, wenn sie zu einer älteren Serverversion gehört.
	c.SendText(jsonMsg(map[string]any{"type": "hello", "version": s.Version, "users": s.Screens.Users(idx), "guest": guest,
		"mic": s.Mic != nil && !guest && s.Mic.Available()}))
	c.SendText(s.recMsg())

	if s.Clip != nil && !guest {
		defer s.Clip.Subscribe(func(u clipboard.Update) {
			m := map[string]any{"type": "clip", "text": u.Text, "image": u.Image, "own": u.Own}
			if len(u.Files) > 0 {
				m["files"], m["name"], m["seq"] = len(u.Files), filepath.Base(u.Files[0]), u.Seq
			}
			c.SendText(jsonMsg(m))
		})()
	}

	follow := &cursorFollower{rect: func() (display.Rect, error) { return s.Screens.Rect(idx) }, c: c}
	defer follow.set(false)
	defer s.Cursor.Subscribe(follow.event)()

	// Der Bildschirm wird erst mit der ersten "size"-Nachricht angemeldet (virtuelle Monitore brauchen die Größe).
	var hub *stream.Hub
	var changed <-chan struct{}
	defer func() {
		if hub != nil {
			hub.Remove(c)
			s.Screens.Detach(idx, changed)
		}
		sent, dropped := c.Counts()
		log.Info("Client getrennt", "dauer", time.Since(start).Round(time.Second), "gesendet", sent, "verworfen", dropped)
	}()

	// Lesen: Steuernachrichten und Eingaben vom Browser.
	readerDone := make(chan struct{})
	defer func() { <-readerDone }() // läuft vor in.Release: keine Eingabe mehr nach dem Loslassen
	var stopAudio, stopMic func()
	var writeMic func([]byte)
	paused := false // der Browser zeigt die Seite gerade nicht an
	go func() {
		defer close(readerDone)
		defer cancel()
		defer func() {
			if stopAudio != nil {
				stopAudio()
			}
			if stopMic != nil {
				stopMic()
			}
		}()
		for {
			typ, b, err := conn.Read(ctx)
			if err != nil {
				return
			}
			if typ != websocket.MessageText {
				if writeMic != nil && len(b) > 1 && b[0] == msgMic {
					writeMic(b[1:])
				}
				continue
			}
			var m clientMsg
			if json.Unmarshal(b, &m) != nil {
				continue
			}
			if input.IsInput(m.Type) {
				if in == nil {
					continue
				}
				if err := in.Handle(m.Msg); err != nil && !inputErrLogged {
					// Typisch: UAC-Dialog oder Sperrbildschirm aktiv (Secure Desktop).
					inputErrLogged = true
					log.Warn("Eingabe fehlgeschlagen", "type", m.Type, "err", err)
				}
				continue
			}
			if guest {
				switch m.Type {
				case "size":
					if hub == nil && !s.viewers.hosted(idx) {
						vw.end("The host is not connected right now")
						return
					}
					if hub != nil {
						continue // the host decides on the size
					}
				case "visible", "cursorpos", "audio", "ping", "settings":
				default:
					continue
				}
				m.Mbit, m.Prefs.FPS = 0, 0 // the encoder is shared, guests do not slow it down
			}
			switch m.Type {
			case "size":
				s.viewers.update(func() { vw.window = fmt.Sprintf("%dx%d@%g", m.W, m.H, m.DPR) })
				if hub == nil {
					attach := func() (*stream.Hub, screens.Info, <-chan struct{}, error) {
						if guest {
							return s.Screens.Join(idx)
						}
						return s.Screens.Attach(idx, m.W, m.H, m.DPR, m.Zoom)
					}
					h, info, ch, err := attach()
					if err != nil {
						log.Warn("Bildschirm nicht verfügbar", "err", err)
						c.SendText(jsonMsg(map[string]string{"type": "error", "text": err.Error()}))
						continue
					}
					hub, changed = h, ch
					go func() { // Moduswechsel: trennen, der Browser verbindet sich neu
						select {
						case <-ch:
							_ = conn.Close(closeMode, "Moduswechsel")
							cancel()
						case <-ctx.Done():
						}
					}()
					c.SendText(jsonMsg(info))
					hub.SetPrefs(c, m.Prefs.stream())
					hub.Add(c)
					log.Info("Bildschirm angemeldet", "modus", info.Mode, "name", info.Name, "size", fmt.Sprintf("%dx%d", info.W, info.H), "skalierung", info.Scale,
						"fenster", fmt.Sprintf("%dx%d@%g", m.W, m.H, m.DPR), "einstellungen", fmt.Sprintf("%+v", m.Prefs))
				} else {
					info, changed, err := s.Screens.Resize(idx, m.W, m.H, m.DPR, m.Zoom)
					if err != nil {
						log.Warn("Größe ändern", "err", err)
					}
					if changed {
						log.Info("Bildschirmgröße geändert", "size", fmt.Sprintf("%dx%d", info.W, info.H), "skalierung", info.Scale)
					}
					c.SendText(jsonMsg(info))
				}
			case "idr":
				if hub != nil {
					c.WantKey()
					if m.Code == "Decoder-Rückstau" {
						hub.Overloaded()
					} else {
						hub.RequestIDR("Browser: " + m.Code)
					}
				}
			case "cursorpos":
				follow.set(m.Down)
			case "visible":
				if hub == nil || paused == !m.Down {
					continue
				}
				// Aus Sicht des Encoders geht und kommt der Client; der Bildschirm bleibt angemeldet (kein Detach).
				if paused = !m.Down; paused {
					hub.Remove(c)
					c.WantKey()
				} else {
					hub.Add(c)
				}
				s.viewers.update(func() { vw.paused = paused })
				log.Info("Fenster sichtbar", "ja", m.Down)
			case "settings":
				if hub != nil {
					log.Info("Einstellungen", "werte", fmt.Sprintf("%+v", m.Prefs), "grund", m.Code)
					hub.SetPrefs(c, m.Prefs.stream())
				}
			case "audio":
				if s.Audio == nil {
					continue
				}
				if stopAudio != nil {
					stopAudio()
					stopAudio = nil
				}
				if m.Down {
					var seq uint32
					stopAudio = s.Audio.Subscribe(func(opus []byte) {
						seq++
						c.PushAudio(stream.AudioMessage(seq, opus))
					})
				}
				s.viewers.update(func() { vw.audio = m.Down })
				log.Info("Ton", "an", m.Down)
			case "mic":
				if s.Mic == nil {
					continue
				}
				if stopMic != nil {
					stopMic()
					stopMic, writeMic = nil, nil
				}
				if m.Down {
					writeMic, stopMic = s.Mic.Start(func(err error) {
						text := "Another browser is using the microphone now."
						if err != nil {
							log.Warn("microphone", "err", err)
							text = "Microphone: " + err.Error()
						}
						s.viewers.update(func() { vw.mic = false })
						c.SendText(jsonMsg(map[string]string{"type": "micended", "text": text}))
					})
				}
				s.viewers.update(func() { vw.mic = m.Down })
				log.Info("microphone", "on", m.Down)
			case "measure":
				if m.Down != measuring {
					measuring = m.Down
					s.Screens.Measure(idx, m.Down)
				}
			case "report":
				if len(m.Text) < 2000 {
					log.Info("Messung", "werte", m.Text)
				}
			case "clip":
				// Läuft vor dem folgenden Strg+V, weil Nachrichten der Reihe nach verarbeitet werden.
				if s.Clip != nil && m.Text != "" && utf8.RuneCountInString(m.Text) <= clipboard.MaxText {
					if err := s.Clip.Set(m.Text); err != nil {
						log.Warn("Zwischenablage setzen", "err", err)
					}
				}
			case "monitors":
				if hub != nil {
					s.Screens.SetMonitors(m.Down)
				}
			case "gather":
				n, err := s.Screens.Gather(idx)
				log.Info("Fenster hergeholt", "anzahl", n, "err", err)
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
	cancel()
	conn.CloseNow()
}
