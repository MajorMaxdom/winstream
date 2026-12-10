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
		t.Fatalf("without password file: %d", c)
	}
}

func TestLoginFlow(t *testing.T) {
	_, path, h := setup(t, "a-really-long-password")
	for p, want := range map[string]int{"/ws": 401, "/app.js": 401, "/": 303, "/login": 200, "/healthz": 200} {
		if c := get(h, p, nil); c != want {
			t.Errorf("%s without sign-in: %d, want %d", p, c, want)
		}
	}
	if w := login(h, "wrong"); len(w.Result().Cookies()) != 0 {
		t.Fatal("cookie despite wrong password")
	}
	ck := login(h, "a-really-long-password").Result().Cookies()
	if len(ck) != 1 || !ck[0].HttpOnly || !ck[0].Secure {
		t.Fatalf("Cookie: %+v", ck)
	}
	if c := get(h, "/ws", ck[0]); c != 200 {
		t.Fatalf("signed in: %d", c)
	}
	bad := *ck[0]
	bad.Value = "9999999999" + bad.Value[10:] // expiry forged
	if c := get(h, "/ws", &bad); c != 401 {
		t.Fatalf("forged cookie: %d", c)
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
		t.Fatal("expiry is ignored")
	}
}

func TestLockout(t *testing.T) {
	a, _, h := setup(t, "a-really-long-password")
	for range freeFails {
		login(h, "wrong")
	}
	if w := login(h, "a-really-long-password"); len(w.Result().Cookies()) != 0 {
		t.Fatal("sign-in despite lock")
	}
	now := time.Now()
	for range 40 {
		a.fail("x", now)
	}
	if d := a.locked("x", now); d <= 0 || d > maxLock {
		t.Fatalf("block %v", d)
	}
}

func TestBrokenFileLocks(t *testing.T) {
	_, path, h := setup(t, "")
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c := get(h, "/", nil); c != 503 {
		t.Fatalf("damaged file: %d, want 503", c)
	}
}

// Parallel requests must not get around the lock.
func TestLockoutParallel(t *testing.T) {
	a, _, h := setup(t, "a-really-long-password")
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() { login(h, "wrong") })
	}
	wg.Wait()
	if n := a.fails["192.0.2.1"].n; n > freeFails+1 {
		t.Fatalf("%d passwords checked, want at most %d", n, freeFails+1)
	}
}

// /healthz shows details only to those who are signed in.
func TestAuthorized(t *testing.T) {
	a, _, h := setup(t, "a-really-long-password")
	r := httptest.NewRequest("GET", "/healthz", nil)
	if a.Authorized(r) {
		t.Error("signed in without cookie")
	}
	ck := login(h, "a-really-long-password").Result().Cookies()[0]
	r.AddCookie(ck)
	if !a.Authorized(r) {
		t.Error("not signed in with cookie")
	}
	bad := httptest.NewRequest("GET", "/healthz", nil)
	bad.AddCookie(&http.Cookie{Name: CookieName, Value: ck.Value + "x"})
	if a.Authorized(bad) {
		t.Error("forged cookie accepted")
	}
	if off, _, _ := setup(t, ""); !off.Authorized(bad) {
		t.Error("without a password everything is open")
	}
}

func TestSignOutAll(t *testing.T) {
	a, path, h := setup(t, "a-really-long-password")
	ck := login(h, "a-really-long-password").Result().Cookies()[0]
	tok, _ := a.Shares.Create(0, time.Hour, time.Now())
	ok := func(c *http.Cookie) bool {
		r := httptest.NewRequest("GET", "/ws", nil)
		r.AddCookie(c)
		return a.Authorized(r)
	}
	if !ok(ck) {
		t.Fatal("not signed in")
	}
	if err := a.SignOutAll(); err != nil {
		t.Fatal(err)
	}
	if ok(ck) {
		t.Error("the old sign-in still works")
	}
	if _, found := a.Shares.Find(tok, time.Now()); found {
		t.Error("the view-only link still works")
	}
	if c := login(h, "a-really-long-password").Result().Cookies(); len(c) != 1 || !ok(c[0]) {
		t.Error("the password no longer works")
	}
	if f, err := read(path); err != nil || len(f.Secret) != 32 {
		t.Errorf("file: %v", err)
	}
}
