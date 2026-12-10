package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestShares(t *testing.T) {
	var s Shares
	now := time.Now()
	tok, sh := s.Create(1, time.Hour, now)
	if got, ok := s.Find(tok, now); !ok || got.ID != sh.ID || got.Screen != 1 {
		t.Fatal("valid token not found")
	}
	if _, ok := s.Find(tok+"x", now); ok {
		t.Error("wrong token accepted")
	}
	if _, ok := s.Find(tok, now.Add(time.Hour)); ok {
		t.Error("expired token accepted")
	}
	tok, sh = s.Create(0, time.Hour, now)
	if !s.Revoke(sh.ID) || s.Revoke(sh.ID) {
		t.Error("revoke")
	}
	if _, ok := s.Find(tok, now); ok {
		t.Error("revoked token accepted")
	}
}

// A guest gets the page and the stream, nothing else.
func TestGuestAccess(t *testing.T) {
	a, _, _ := setup(t, "richtig-langes-passwort")
	tok, _ := a.Shares.Create(0, time.Hour, time.Now())
	h := a.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}), "/login", "/healthz")
	for _, c := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/", 200}, {"GET", "/app.js", 200}, {"GET", "/style.css", 200}, {"GET", "/ws", 200},
		{"GET", "/files", 401}, {"POST", "/files", 401}, {"GET", "/clip", 401}, {"POST", "/clip", 401},
		{"GET", "/api/status", 401}, {"POST", "/api/restart", 401}, {"GET", "/api/recordings/x.js", 401}, {"POST", "/app.js", 401},
	} {
		r := httptest.NewRequest(c.method, c.path, nil)
		r.AddCookie(&http.Cookie{Name: ViewCookie, Value: tok})
		w := httptest.NewRecorder()
		if h.ServeHTTP(w, r); w.Code != c.want {
			t.Errorf("%s %s: %d, want %d", c.method, c.path, w.Code, c.want)
		}
		if a.Authorized(r) {
			t.Error("guest counts as signed in")
		}
	}
}
