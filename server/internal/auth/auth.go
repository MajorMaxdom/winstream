// Package auth schützt winstream mit einem Passwort, der einzigen Anmeldung neben der LAN-Firewall.
//
// Die Datei data/auth.json (scripts/set-password.ps1) enthält Salt und PBKDF2-Hash des Passworts sowie ein
// zufälliges Geheimnis, mit dem die Sitzungs-Cookies signiert werden. Ein neues Passwort erzeugt ein neues
// Geheimnis: Alle alten Anmeldungen sind damit ungültig. Fehlt die Datei, ist die Anmeldung aus.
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

	freeFails = 5 // so viele Fehlversuche ohne Wartezeit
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

// Auth liest die Passwortdatei bei Änderungen neu, ein Neustart ist nicht nötig.
type Auth struct {
	path   string
	log    *slog.Logger
	secure bool // Cookie nur über HTTPS
	Shares Shares

	mu    sync.Mutex
	mtime time.Time
	f     *file
	ferr  error
	fails map[string]*fails

	hashMu sync.Mutex // höchstens eine (teure) Passwortprüfung gleichzeitig
}

func New(path string, secureCookie bool, log *slog.Logger) *Auth {
	return &Auth{path: path, secure: secureCookie, log: log, fails: map[string]*fails{}}
}

// load liefert nil, nil, wenn kein Passwort gesetzt ist. Eine defekte Datei ist ein Fehler und sperrt den
// Zugang, statt ihn stillschweigend zu öffnen.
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
		return nil, fmt.Errorf("%s: unvollständig, scripts/set-password.ps1 erneut ausführen", path)
	}
	return &f, nil
}

// Enabled meldet, ob ein Passwort gesetzt ist.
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

// LocalToken stellt eine Anmeldung für lokale Werkzeuge (Smoke-Test) aus, die die Passwortdatei lesen dürfen.
// "" = Anmeldung ist aus.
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

// Authorized meldet, ob die Anfrage angemeldet ist (oder kein Passwort gesetzt ist).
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

// Middleware lässt nur angemeldete Anfragen durch. open sind Pfade ohne Anmeldung.
func (a *Auth) Middleware(next http.Handler, open ...string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, err := a.load()
		if err != nil {
			a.log.Error("Passwortdatei", "err", err)
			http.Error(w, "Anmeldung nicht verfügbar, siehe Server-Log", http.StatusServiceUnavailable)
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
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		http.Error(w, "nicht angemeldet", http.StatusUnauthorized)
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

// Login prüft das Passwort aus dem Formularfeld "password" und setzt das Sitzungs-Cookie.
func (a *Auth) Login(w http.ResponseWriter, r *http.Request) {
	f, err := a.load()
	if err != nil || f == nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	pw := r.PostFormValue("password") // vor der Sperre lesen: Ein langsamer Client darf andere nicht aufhalten
	// Sperre prüfen, Passwort prüfen und Fehlversuch zählen gehören zusammen, sonst umgehen parallele
	// Anfragen die Wartezeit.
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
		a.log.Warn("Anmeldung fehlgeschlagen", "remote", host, "versuche", n)
		http.Redirect(w, r, "/login?e=pw", http.StatusSeeOther)
		return
	}
	a.mu.Lock()
	delete(a.fails, host)
	a.mu.Unlock()
	a.log.Info("angemeldet", "remote", host)
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: f.token(time.Now()), Path: "/", HttpOnly: true,
		Secure: a.secure, SameSite: http.SameSiteLaxMode, MaxAge: int(sessionTTL.Seconds())})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (a *Auth) locked(host string, now time.Time) time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	if e := a.fails[host]; e != nil {
		return e.until.Sub(now)
	}
	return 0
}

// fail zählt Fehlversuche pro Adresse; ab freeFails verdoppelt sich die Wartezeit bis maxLock.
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
