// Package httpserver serves the web frontend and the WebSocket stream.
package httpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"net/netip"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"

	"winstream/server/internal/audio"
	"winstream/server/internal/auth"
	"winstream/server/internal/clipboard"
	"winstream/server/internal/cursor"
	"winstream/server/internal/desk"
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
	NewInput func(rect func() (display.Rect, error)) *input.Session // nil = no input
	Version  string
	Clip     *clipboard.Clipboard // nil = no shared clipboard
	Audio    *audio.Streamer      // nil = no sound
	Mic      *audio.Mic           // nil = no microphone
	Cursor   *cursor.Watcher
	Auth     *auth.Auth
	Health   func() health.Report
	Started  time.Time
	Recorder *record.Recorder
	Restart  func(target string) error // nil = not possible
	// TrustedProxies: X-Forwarded-For is only trusted from these addresses.
	TrustedProxies []netip.Prefix

	viewers viewers
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	_ = mime.AddExtensionType(".webmanifest", "application/manifest+json")
	static := http.FileServerFS(s.Static)
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		// Embedded files have no modification date: without no-cache old code would run after updates.
		w.Header().Set("Cache-Control", "no-cache")
		if r.URL.Path == "/" && startPage(r) && s.Auth.Authorized(r) {
			http.ServeFileFS(w, r, s.Static, "start.html")
			return
		}
		static.ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /desktop", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, s.Static, "index.html")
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
	// Foreign web pages must neither sign in (CrossOriginProtection) nor open the WebSocket
	// (websocket.Accept checks the origin) nor embed winstream in a frame.
	h := http.NewCrossOriginProtection().Handler(mux)
	h = s.Auth.Middleware(h, "/login", "/login.js", "/style.css", "/healthz", "/view", "/manifest.webmanifest", "/icon-192.png", "/icon-512.png")
	h = realIP(h, s.TrustedProxies)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; connect-src 'self' ws: wss:; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		h.ServeHTTP(w, r)
	})
}

const writeTimeout = 3 * time.Second

// closeMode tells the browser that the physical monitors were switched on or off.
const closeMode websocket.StatusCode = 4001

// msgMic is the first byte of a binary message with microphone sound (48 kHz, mono, 16 bit).
const msgMic = 1

type clientMsg struct {
	input.Msg
	T    int64   `json:"t"`
	W    int     `json:"w"` // "size": window size of the client
	H    int     `json:"h"`
	DPR  float64 `json:"dpr"`  // "size": devicePixelRatio of the client
	Zoom int     `json:"zoom"` // "size": chosen scaling in percent (0 = 100)
	RTT  float64 `json:"rtt"`  // "ping": shortest round trip of the last pings in ms (0 = none yet)
	Prefs
}

// Prefs are the browser's settings in "size" and "settings".
type Prefs struct {
	Full bool `json:"full"`   // full colour resolution (4:4:4)
	Mbit int  `json:"mbit"`   // 0 = as configured
	FPS  int  `json:"fps"`    // 0 = as configured
	Cur  bool `json:"cursor"` // draws the mouse pointer itself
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
		s.Log.Warn("WebSocket accept", "err", err)
		return
	}
	conn.SetReadLimit(4 << 20) // text from the clipboard (at most clipboard.MaxText characters)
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
	// A single program (Appstream): its slot index is only known after AttachApp. Guests cannot open programs.
	appRef, isApp := screens.AppRef{Config: -1}, false
	if q := r.URL.Query(); !guest {
		if v := q.Get("app"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n >= 0 {
				appRef.Config, isApp = n, true
			}
		} else if v := q.Get("window"); v != "" {
			if h, err := strconv.ParseUint(v, 10, 64); err == nil && h != 0 {
				appRef.Window, isApp = uintptr(h), true
			}
		}
	}
	if isApp {
		idx = -1
	}
	var cur atomic.Int32 // idx for the goroutines of input and pointer
	cur.Store(int32(idx))
	rect := func() (display.Rect, error) { return s.Screens.Rect(int(cur.Load())) }
	c := stream.NewClient()
	c.Passive = guest
	log := s.Log.With("remote", r.RemoteAddr, "screen", idx)
	log.Info("client connected")
	vw := newViewer(c, idx, r, start)
	// The browser must learn why it was disconnected, otherwise it connects again at once. So the connection stays open
	// until it has confirmed (at most 5 s), even if writing pictures already fails.
	closing, closed := make(chan struct{}), make(chan struct{})
	var once sync.Once
	end := func(code websocket.StatusCode, reason string) {
		once.Do(func() {
			close(closing)
			_ = conn.Close(code, reason)
			close(closed)
			cancel()
		})
	}
	vw.end = func(reason string) { end(closeEnded, reason) }
	if guest {
		vw.share = share.ID
		t := time.AfterFunc(time.Until(share.Expires), func() { vw.end("This link has expired") })
		defer t.Stop()
	}
	if c, err := r.Cookie(auth.CookieName); err == nil {
		vw.session = c.Value
	}
	remove := s.viewers.add(vw)
	if !guest && desk.LeftAlone() {
		log.Info("taking the desktop back")
		if err := desk.TakeBack(); err != nil {
			log.Warn("take the desktop back", "err", err)
		}
	}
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
		in = s.NewInput(rect)
		defer in.Release()
	}
	inputErrLogged := false
	measuring := false
	defer func() {
		if measuring {
			s.Screens.Measure(idx, false)
		}
	}()

	// The page reloads itself if it belongs to an older server version.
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

	follow := &cursorFollower{rect: rect, c: c}
	defer follow.set(false)
	defer s.Cursor.Subscribe(follow.event)()

	// The screen is only registered with the first "size" message (virtual monitors need the size).
	var hub *stream.Hub
	var changed <-chan struct{}
	defer func() {
		if hub != nil {
			hub.Remove(c)
			s.Screens.Detach(idx, changed)
		}
		sent, dropped := c.Counts()
		log.Info("client disconnected", "duration", time.Since(start).Round(time.Second), "sent", sent, "dropped", dropped)
	}()

	// Reading: control messages and input from the browser.
	readerDone := make(chan struct{})
	defer func() { <-readerDone }() // runs before in.Release: no more input after releasing the keys
	var stopAudio, stopMic func()
	var writeMic func([]byte)
	paused := false // the browser is not showing the page at the moment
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
			if m.Type == "lockws" {
				if in != nil { // only the host, guests have no input
					in.Release() // no key stays pressed behind the lock screen
					if err := input.LockWorkStation(); err != nil {
						log.Warn("lock failed", "err", err)
					} else {
						log.Info("Windows locked from the browser")
					}
				}
				continue
			}
			if input.IsInput(m.Type) {
				if in == nil {
					continue
				}
				if err := in.Handle(m.Msg); err != nil && !inputErrLogged {
					// Typically a UAC dialog or the lock screen is active (secure desktop).
					inputErrLogged = true
					log.Warn("input failed", "type", m.Type, "err", err)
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
						if isApp {
							i, h, info, ch, err := s.Screens.AttachApp(ctx, appRef, m.W, m.H, m.DPR, m.Zoom)
							if err == nil {
								idx = i // read by the deferred Detach only after this goroutine has ended
								cur.Store(int32(i))
								s.viewers.update(func() { vw.screen = i })
							}
							return h, info, ch, err
						}
						return s.Screens.Attach(idx, m.W, m.H, m.DPR, m.Zoom)
					}
					h, info, ch, err := attach()
					if err != nil {
						log.Warn("screen not available", "err", err)
						c.SendText(jsonMsg(map[string]string{"type": "error", "text": err.Error()}))
						continue
					}
					hub, changed = h, ch
					go func() { // mode change: disconnect, the browser connects again
						select {
						case <-ch:
							end(closeMode, "mode change")
						case <-ctx.Done():
						}
					}()
					c.SendText(jsonMsg(info))
					hub.SetPrefs(c, m.Prefs.stream())
					hub.Add(c)
					log.Info("screen attached", "mode", info.Mode, "name", info.Name, "size", fmt.Sprintf("%dx%d", info.W, info.H), "scaling", info.Scale,
						"window", fmt.Sprintf("%dx%d@%g", m.W, m.H, m.DPR), "settings", fmt.Sprintf("%+v", m.Prefs))
				} else {
					info, changed, err := s.Screens.Resize(idx, m.W, m.H, m.DPR, m.Zoom)
					if err != nil {
						log.Warn("change size", "err", err)
					}
					if changed {
						log.Info("screen size changed", "size", fmt.Sprintf("%dx%d", info.W, info.H), "scaling", info.Scale)
					}
					c.SendText(jsonMsg(info))
				}
			case "idr":
				if hub != nil {
					c.WantKey()
					if m.Code == "decoder backlog" {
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
				// For the encoder the client leaves and returns; the screen stays registered (no Detach).
				if paused = !m.Down; paused {
					hub.Remove(c)
					c.WantKey()
				} else {
					hub.Add(c)
					if isApp { // the tab of this program is in front again: so are its keys
						s.Screens.Focus(idx)
					}
				}
				s.viewers.update(func() { vw.paused = paused })
				log.Info("window visible", "visible", m.Down)
			case "settings":
				if hub != nil {
					log.Info("settings", "values", fmt.Sprintf("%+v", m.Prefs), "reason", m.Code)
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
				log.Info("sound", "on", m.Down)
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
					log.Info("measurement", "values", m.Text)
				}
			case "clip":
				// Runs before the following Ctrl+V, because messages are processed in order.
				if s.Clip != nil && m.Text != "" && utf8.RuneCountInString(m.Text) <= clipboard.MaxText {
					if err := s.Clip.Set(m.Text); err != nil {
						log.Warn("set clipboard", "err", err)
					}
				}
			case "monitors":
				if hub != nil {
					s.Screens.SetMonitors(m.Down)
				}
			case "gather":
				n, err := s.Screens.Gather(idx)
				log.Info("windows gathered", "count", n, "err", err)
			case "ping":
				c.SetRTT(m.RTT)
				pong, _ := json.Marshal(map[string]any{"type": "pong", "t": m.T, "server": time.Now().UnixMicro()})
				c.SendText(pong)
			}
		}
	}()

	// Writing: control messages and frames, never more than one pending.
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
			log.Info("write error", "err", err)
			break
		}
	}
	select {
	case <-closing:
		<-closed
	default:
	}
	cancel()
	conn.CloseNow()
}

// startPage reports whether / shows the start page: without parameters of the stream page. Old bookmarks
// (/?screen=1), view-only links and the stream page of a program (/?app=, /?window=) open the stream page.
func startPage(r *http.Request) bool {
	q := r.URL.Query()
	for _, k := range []string{"screen", "app", "window", "size", "measure"} {
		if q.Has(k) {
			return false
		}
	}
	return true
}
