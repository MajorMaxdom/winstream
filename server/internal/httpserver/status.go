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

// details adds to /healthz for callers who are signed in.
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
	Window    string `json:"window,omitempty"` // CSS pixels @ pixel density
	Audio     bool   `json:"audio"`
	Mic       bool   `json:"mic"`
	Paused    bool   `json:"paused"` // tab in the background, gets no pictures
	Sent      uint64 `json:"frames_sent"`
	Dropped   uint64 `json:"frames_dropped"`
}

// viewer is a connected browser.
type viewer struct {
	id      string
	share   string // ID of the view-only link, "" = regular user
	end     func(reason string)
	session string // sign-in cookie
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
	list []*viewer // in the order of connecting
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

// regular reports whether a regular user is connected.
func (v *viewers) regular() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return slices.ContainsFunc(v.list, func(x *viewer) bool { return x.share == "" })
}

func (v *viewers) empty() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return len(v.list) == 0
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
	out := []clientStatus{} // empty instead of null in JSON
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

// browserName shortens the user agent to "Firefox 162, macOS".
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

// handleHealth is reachable without sign-in and then only reveals the state. Those signed in get all details.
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
