package httpserver

import (
	"fmt"
	"net"
	"net/http"
	"slices"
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
	Screen    int    `json:"screen"`
	Address   string `json:"address"`
	Browser   string `json:"browser"`
	Connected string `json:"connected"`
	Window    string `json:"window,omitempty"` // CSS-Pixel @ Pixeldichte
	Audio     bool   `json:"audio"`
	Paused    bool   `json:"paused"` // Tab im Hintergrund, bekommt keine Bilder
	Sent      uint64 `json:"frames_sent"`
	Dropped   uint64 `json:"frames_dropped"`
}

// viewer ist ein verbundener Browser.
type viewer struct {
	c       *stream.Client
	screen  int
	address string
	browser string
	start   time.Time
	window  string
	audio   bool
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
		out = append(out, clientStatus{Screen: x.screen + 1, Address: x.address, Browser: x.browser, Connected: since(now, x.start),
			Window: x.window, Audio: x.audio, Paused: x.paused, Sent: sent, Dropped: dropped})
	}
	return out
}

func since(now, t time.Time) string { return now.Sub(t).Round(time.Second).String() }

func newViewer(c *stream.Client, screen int, r *http.Request, now time.Time) *viewer {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return &viewer{c: c, screen: screen, address: host, browser: browserName(r.UserAgent()), start: now}
}

// browserName kürzt den User-Agent auf "Firefox 162, macOS".
func browserName(ua string) string {
	name := "unbekannt"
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
	now := time.Now()
	mode, scr := s.Screens.Status()
	_, _ = fmt.Fprintf(w, "%s\n", jsonIndent(details{Report: rep, Version: s.Version, Started: s.Started.Format(time.RFC3339),
		Uptime: since(now, s.Started), Mode: mode, Screens: scr, Clients: s.viewers.status(now)}))
}
