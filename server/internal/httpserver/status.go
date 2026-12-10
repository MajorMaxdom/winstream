package httpserver

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"winstream/server/internal/health"
	"winstream/server/internal/screens"
	"winstream/server/internal/stream"
)

// details ergänzt /healthz für angemeldete Aufrufer.
type details struct {
	health.Report
	Version string           `json:"version"`
	Started string           `json:"started"`
	Uptime  string           `json:"uptime"`
	Mode    string           `json:"mode"` // physical | virtual | idle
	Screens []screens.Status `json:"screens"`
	Clients []clientStatus   `json:"clients"`
}

type clientStatus struct {
	ID        string `json:"id"`
	Guest     bool   `json:"guest"` // view-only link
	Screen    int    `json:"screen"`
	Address   string `json:"address"`
	Browser   string `json:"browser"`
	Connected string `json:"connected"`
	Window    string `json:"window,omitempty"` // CSS-Pixel @ Pixeldichte
	Audio     bool   `json:"audio"`
	Mic       bool   `json:"mic"`
	Paused    bool   `json:"paused"` // Tab im Hintergrund, bekommt keine Bilder
	Sent      uint64 `json:"frames_sent"`
	Dropped   uint64 `json:"frames_dropped"`
}

// viewer ist ein verbundener Browser.
type viewer struct {
	id      string
	share   string // ID of the view-only link, "" = regular user
	end     func(reason string)
	c       *stream.Client
	screen  int
	address string
	browser string
	start   time.Time
	window  string
	audio   bool
	mic     bool
	paused  bool
}

type viewers struct {
	mu   sync.Mutex
	list []*viewer // in der Reihenfolge der Verbindung
}

func (v *viewers) add(x *viewer) (remove func()) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.list = append(v.list, x)
	return func() {
		v.mu.Lock()
		defer v.mu.Unlock()
		v.list = slices.DeleteFunc(v.list, func(o *viewer) bool { return o == x })
	}
}

// close ends all matching connections; the browsers do not reconnect on their own.
func (v *viewers) close(match func(*viewer) bool, reason string) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	found := false
	for _, x := range v.list {
		if match(x) {
			found = true
			go x.end(reason)
		}
	}
	return found
}

func (v *viewers) broadcast(msg []byte) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, x := range v.list {
		x.c.SendText(msg)
	}
}

// hosted reports whether a regular user is watching this screen.
func (v *viewers) hosted(screen int) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return slices.ContainsFunc(v.list, func(x *viewer) bool { return x.share == "" && x.screen == screen })
}

func (v *viewers) update(f func()) {
	v.mu.Lock()
	defer v.mu.Unlock()
	f()
}

func (v *viewers) status(now time.Time) []clientStatus {
	v.mu.Lock()
	defer v.mu.Unlock()
	out := []clientStatus{} // leer statt null im JSON
	for _, x := range v.list {
		sent, dropped := x.c.Counts()
		out = append(out, clientStatus{ID: x.id, Guest: x.share != "", Screen: x.screen + 1, Address: x.address, Browser: x.browser, Connected: since(now, x.start),
			Window: x.window, Audio: x.audio, Mic: x.mic, Paused: x.paused, Sent: sent, Dropped: dropped})
	}
	return out
}

func since(now, t time.Time) string { return now.Sub(t).Round(time.Second).String() }

func newViewer(c *stream.Client, screen int, r *http.Request, now time.Time) *viewer {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	id := make([]byte, 6)
	_, _ = rand.Read(id)
	return &viewer{id: hex.EncodeToString(id), c: c, screen: screen, address: host, browser: browserName(r.UserAgent()), start: now}
}

// browserName kürzt den User-Agent auf "Firefox 162, macOS".
func browserName(ua string) string {
	name := "unknown"
	for _, b := range [][2]string{{"Edg/", "Edge"}, {"OPR/", "Opera"}, {"Firefox/", "Firefox"}, {"Chrome/", "Chrome"}, {"Version/", "Safari"}} {
		if _, rest, ok := strings.Cut(ua, b[0]); ok {
			major := rest[:len(rest)-len(strings.TrimLeft(rest, "0123456789"))]
			name = strings.TrimSpace(b[1] + " " + major)
			break
		}
	}
	for _, o := range [][2]string{{"Windows", "Windows"}, {"Android", "Android"}, {"iPhone", "iOS"}, {"iPad", "iPadOS"}, {"Mac OS X", "macOS"}, {"Linux", "Linux"}} {
		if strings.Contains(ua, o[0]) {
			return name + ", " + o[1]
		}
	}
	return name
}

// handleHealth ist ohne Anmeldung erreichbar und verrät dann nur den Zustand. Angemeldete bekommen alle Einzelheiten.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	rep := s.Health()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if rep.Status != health.OK {
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	if !s.Auth.Authorized(r) {
		_, _ = w.Write(append(jsonMsg(rep), '\n'))
		return
	}
	_, _ = fmt.Fprintf(w, "%s\n", jsonIndent(s.details(rep)))
}

func (s *Server) details(rep health.Report) details {
	now := time.Now()
	mode, scr := s.Screens.Status()
	return details{Report: rep, Version: s.Version, Started: s.Started.Format(time.RFC3339),
		Uptime: since(now, s.Started), Mode: mode, Screens: scr, Clients: s.viewers.status(now)}
}

func itoa(n int) string { return strconv.Itoa(n) }
