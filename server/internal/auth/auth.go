// Package auth protects winstream with a password, the only sign-in besides the LAN firewall.
//
// The file data/auth.json (scripts/set-password.ps1) contains salt and PBKDF2 hash of the password and a random
// secret that signs the session cookies. A new password creates a new secret, which makes all earlier
// sign-ins invalid. Without the file there is no sign-in.
package auth

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	CookieName = "winstream"
	sessionTTL = 7 * 24 * time.Hour

	freeFails = 5 // this many failed attempts without a waiting time
	maxLock   = 5 * time.Minute
	maxHosts  = 1000
)

type file struct {
	Iterations int    `json:"iterations"`
	Salt       []byte `json:"salt"`
	Hash       []byte `json:"hash"`
	Secret     []byte `json:"secret"`
}

type fails struct {
	n     int
	until time.Time
	last  time.Time
}

// Auth reads the password file again when it changes, no restart is needed.
type Auth struct {
	path   string
	log    *slog.Logger
	secure bool // cookie only over HTTPS
	Shares Shares

	mu    sync.Mutex
	mtime time.Time
	f     *file
	ferr  error
	fails map[string]*fails

	hashMu sync.Mutex // at most one (expensive) password check at a time
}

func New(path string, secureCookie bool, log *slog.Logger) *Auth {
	return &Auth{path: path, secure: secureCookie, log: log, fails: map[string]*fails{}}
}

// load returns nil, nil if no password is set. A damaged file is an error and blocks the access instead of
// silently opening it.
func (a *Auth) load() (*file, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	st, err := os.Stat(a.path)
	if errors.Is(err, fs.ErrNotExist) {
		a.f, a.ferr, a.mtime = nil, nil, time.Time{}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if st.ModTime().Equal(a.mtime) {
		return a.f, a.ferr
	}
	a.mtime = st.ModTime()
	a.f, a.ferr = read(a.path)
	return a.f, a.ferr
}

func read(path string) (*file, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f file
	if err := json.Unmarshal([]byte(strings.TrimPrefix(string(b), "\ufeff")), &f); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if f.Iterations < 100_000 || len(f.Salt) < 16 || len(f.Hash) != 32 || len(f.Secret) < 32 {
		return nil, fmt.Errorf("%s: incomplete, run scripts/set-password.ps1 again", path)
	}
	return &f, nil
}

// Enabled reports whether a password is set.
func (a *Auth) Enabled() (bool, error) {
	f, err := a.load()
	return f != nil || err != nil, err
}

func (f *file) sign(exp string) string {
	m := hmac.New(sha256.New, f.Secret)
	m.Write([]byte("winstream-session:" + exp))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func (f *file) token(now time.Time) string {
	exp := strconv.FormatInt(now.Add(sessionTTL).Unix(), 10)
	return exp + "." + f.sign(exp)
}

func (f *file) valid(tok string, now time.Time) bool {
	exp, sig, ok := strings.Cut(tok, ".")
	if !ok || !hmac.Equal([]byte(sig), []byte(f.sign(exp))) {
		return false
	}
	sec, err := strconv.ParseInt(exp, 10, 64)
	return err == nil && now.Unix() < sec
}

// LocalToken issues a sign-in for local tools (smoke test) that may read the password file.
// "" = there is no sign-in.
func LocalToken(path string) (string, error) {
	f, err := read(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return f.token(time.Now()), nil
}

// Authorized reports whether the request is signed in (or no password is set).
func (a *Auth) Authorized(r *http.Request) bool {
	f, err := a.load()
	if err != nil {
		return false
	}
	return f == nil || f.validRequest(r)
}

func (f *file) validRequest(r *http.Request) bool {
	c, err := r.Cookie(CookieName)
	return err == nil && f.valid(c.Value, time.Now())
}

// Middleware only lets requests through that are signed in. open are paths without sign-in.
func (a *Auth) Middleware(next http.Handler, open ...string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, err := a.load()
		if err != nil {
			a.log.Error("password file", "err", err)
			http.Error(w, "sign-in not available, see the server log", http.StatusServiceUnavailable)
			return
		}
		if f == nil {
			next.ServeHTTP(w, r)
			return
		}
		for _, p := range open {
			if r.URL.Path == p {
				next.ServeHTTP(w, r)
				return
			}
		}
		if f.validRequest(r) {
			next.ServeHTTP(w, r)
			return
		}
		if _, ok := a.Shares.FromRequest(r); ok && guestPath(r) {
			next.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/" || r.URL.Path == "/desktop" {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		http.Error(w, "not signed in", http.StatusUnauthorized)
	})
}

// guestPath lists what a view-only link opens: the page itself and the stream.
func guestPath(r *http.Request) bool {
	p := r.URL.Path
	if r.Method != http.MethodGet || strings.Count(p, "/") != 1 {
		return false
	}
	return p == "/" || p == "/ws" || strings.HasSuffix(p, ".js") || strings.HasSuffix(p, ".css")
}

// Login checks the password from the form field "password" and sets the session cookie.
func (a *Auth) Login(w http.ResponseWriter, r *http.Request) {
	f, err := a.load()
	if err != nil || f == nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	pw := r.PostFormValue("password") // read before locking: a slow client must not hold up others
	// Checking the lock, checking the password and counting the failure belong together, otherwise parallel
	// requests get around the waiting time.
	a.hashMu.Lock()
	defer a.hashMu.Unlock()
	if wait := a.locked(host, time.Now()); wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		http.Redirect(w, r, "/login?e=wait", http.StatusSeeOther)
		return
	}
	h, err := pbkdf2.Key(sha256.New, pw, f.Salt, f.Iterations, len(f.Hash))
	if err != nil || subtle.ConstantTimeCompare(h, f.Hash) != 1 {
		n := a.fail(host, time.Now())
		a.log.Warn("sign-in failed", "remote", host, "attempts", n)
		http.Redirect(w, r, "/login?e=pw", http.StatusSeeOther)
		return
	}
	a.mu.Lock()
	delete(a.fails, host)
	a.mu.Unlock()
	a.log.Info("signed in", "remote", host)
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: f.token(time.Now()), Path: "/", HttpOnly: true,
		Secure: a.secure, SameSite: http.SameSiteLaxMode, MaxAge: int(sessionTTL.Seconds())})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// SignOut removes the cookie of this browser.
func (a *Auth) SignOut(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: CookieName, Path: "/", HttpOnly: true, Secure: a.secure, SameSite: http.SameSiteLaxMode, MaxAge: -1})
}

// SignOutAll makes all sign-ins and view-only links invalid; the password stays the same.
func (a *Auth) SignOutAll() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	f, err := read(a.path)
	if err != nil {
		return err
	}
	f.Secret = random(32)
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	// Written in place: a new file would lose the tight permissions of the old one.
	if err := os.WriteFile(a.path, b, 0o600); err != nil {
		return err
	}
	a.mtime = time.Time{} // read again with the next request
	a.Shares.RevokeAll()
	return nil
}

func (a *Auth) locked(host string, now time.Time) time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	if e := a.fails[host]; e != nil {
		return e.until.Sub(now)
	}
	return 0
}

// fail counts failed attempts per address; from freeFails on the waiting time doubles up to maxLock.
func (a *Auth) fail(host string, now time.Time) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.fails) >= maxHosts {
		for h, e := range a.fails {
			if now.Sub(e.last) > maxLock {
				delete(a.fails, h)
			}
		}
	}
	e := a.fails[host]
	if e == nil {
		e = &fails{}
		a.fails[host] = e
	}
	e.n++
	e.last = now
	if over := e.n - freeFails; over >= 0 {
		e.until = now.Add(min(time.Second<<min(over, 10), maxLock))
	}
	return e.n
}
