package auth

import (
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func setup(t *testing.T, pw string) (*Auth, string, http.Handler) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "auth.json")
	if pw != "" {
		salt := []byte("0123456789abcdef")
		h, _ := pbkdf2.Key(sha256.New, pw, salt, 100_000, 32)
		b, _ := json.Marshal(file{Iterations: 100_000, Salt: salt, Hash: h, Secret: []byte(strings.Repeat("s", 32))})
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a := New(path, true, slog.New(slog.DiscardHandler))
	mux := http.NewServeMux()
	mux.HandleFunc("POST /login", a.Login)
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	return a, path, a.Middleware(mux, "/login", "/healthz")
}

func get(h http.Handler, path string, c *http.Cookie) int {
	r := httptest.NewRequest("GET", path, nil)
	if c != nil {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code
}

func login(h http.Handler, pw string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/login", strings.NewReader(url.Values{"password": {pw}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestOffWithoutFile(t *testing.T) {
	_, _, h := setup(t, "")
	if c := get(h, "/ws", nil); c != 200 {
		t.Fatalf("ohne Passwortdatei: %d", c)
	}
}

func TestLoginFlow(t *testing.T) {
	_, path, h := setup(t, "richtig-langes-passwort")
	for p, want := range map[string]int{"/ws": 401, "/app.js": 401, "/": 303, "/login": 200, "/healthz": 200} {
		if c := get(h, p, nil); c != want {
			t.Errorf("%s ohne Anmeldung: %d, erwartet %d", p, c, want)
		}
	}
	if w := login(h, "falsch"); len(w.Result().Cookies()) != 0 {
		t.Fatal("Cookie trotz falschem Passwort")
	}
	ck := login(h, "richtig-langes-passwort").Result().Cookies()
	if len(ck) != 1 || !ck[0].HttpOnly || !ck[0].Secure {
		t.Fatalf("Cookie: %+v", ck)
	}
	if c := get(h, "/ws", ck[0]); c != 200 {
		t.Fatalf("angemeldet: %d", c)
	}
	bad := *ck[0]
	bad.Value = "9999999999" + bad.Value[10:] // Ablaufzeit gefälscht
	if c := get(h, "/ws", &bad); c != 401 {
		t.Fatalf("gefälschtes Cookie: %d", c)
	}
	tok, err := LocalToken(path)
	if err != nil || get(h, "/ws", &http.Cookie{Name: CookieName, Value: tok}) != 200 {
		t.Fatalf("LocalToken: %v", err)
	}
}

func TestExpired(t *testing.T) {
	f := &file{Secret: []byte(strings.Repeat("s", 32))}
	tok := f.token(time.Now())
	if !f.valid(tok, time.Now()) || f.valid(tok, time.Now().Add(sessionTTL+time.Second)) {
		t.Fatal("Ablaufzeit wird nicht beachtet")
	}
}

func TestLockout(t *testing.T) {
	a, _, h := setup(t, "richtig-langes-passwort")
	for range freeFails {
		login(h, "falsch")
	}
	if w := login(h, "richtig-langes-passwort"); len(w.Result().Cookies()) != 0 {
		t.Fatal("Anmeldung trotz Sperre")
	}
	now := time.Now()
	for range 40 {
		a.fail("x", now)
	}
	if d := a.locked("x", now); d <= 0 || d > maxLock {
		t.Fatalf("Sperre %v", d)
	}
}

func TestBrokenFileLocks(t *testing.T) {
	_, path, h := setup(t, "")
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c := get(h, "/", nil); c != 503 {
		t.Fatalf("defekte Datei: %d, erwartet 503", c)
	}
}

// Parallele Anfragen dürfen die Sperre nicht umgehen.
func TestLockoutParallel(t *testing.T) {
	a, _, h := setup(t, "richtig-langes-passwort")
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() { login(h, "falsch") })
	}
	wg.Wait()
	if n := a.fails["192.0.2.1"].n; n > freeFails+1 {
		t.Fatalf("%d Passwörter geprüft, erwartet höchstens %d", n, freeFails+1)
	}
}

// /healthz zeigt Einzelheiten nur Angemeldeten.
func TestAuthorized(t *testing.T) {
	a, _, h := setup(t, "richtig-langes-passwort")
	r := httptest.NewRequest("GET", "/healthz", nil)
	if a.Authorized(r) {
		t.Error("ohne Cookie angemeldet")
	}
	ck := login(h, "richtig-langes-passwort").Result().Cookies()[0]
	r.AddCookie(ck)
	if !a.Authorized(r) {
		t.Error("mit Cookie nicht angemeldet")
	}
	bad := httptest.NewRequest("GET", "/healthz", nil)
	bad.AddCookie(&http.Cookie{Name: CookieName, Value: ck.Value + "x"})
	if a.Authorized(bad) {
		t.Error("gefälschtes Cookie akzeptiert")
	}
	if off, _, _ := setup(t, ""); !off.Authorized(bad) {
		t.Error("ohne Passwort ist alles offen")
	}
}
