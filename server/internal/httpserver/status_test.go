package httpserver

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"winstream/server/internal/stream"
)

func TestBrowserName(t *testing.T) {
	for ua, want := range map[string]string{
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; rv:162.0) Gecko/20100101 Firefox/162.0":                                             "Firefox 162, macOS",
		"Mozilla/5.0 (X11; Ubuntu; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0":                                                   "Firefox 140, Linux",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/145.0.0.0 Safari/537.36 Edg/145.0.0.0":    "Edge 145, Windows",
		"Mozilla/5.0 (Linux; Android 15) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/145.0.0.0 Mobile Safari/537.36":                     "Chrome 145, Android",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 19_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/19.0 Mobile Safari/604.1": "Safari 19, iOS",
		"Chrome/": "Chrome", "": "unbekannt", "Go-http-client/1.1": "unbekannt",
	} {
		if got := browserName(ua); got != want {
			t.Errorf("%q: %q, erwartet %q", ua, got, want)
		}
	}
}

func TestViewers(t *testing.T) {
	var v viewers
	now := time.Now()
	r := httptest.NewRequest("GET", "/ws", nil)
	r.RemoteAddr = "192.168.178.98:5000"
	a := newViewer(stream.NewClient(), 0, r, now.Add(-90*time.Second))
	remove := v.add(a)
	v.update(func() { a.audio = true })
	got := v.status(now)
	if len(got) != 1 || got[0].Screen != 1 || got[0].Address != "192.168.178.98" || got[0].Connected != "1m30s" || !got[0].Audio {
		t.Fatalf("%+v", got)
	}
	remove()
	if s := string(jsonIndent(v.status(now))); strings.TrimSpace(s) != "[]" {
		t.Errorf("leer erwartet, %s", s)
	}
}
