package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"slices"
	"sync"
	"time"
)

// ViewCookie identifies a guest who opened a view-only link.
const ViewCookie = "winstream_view"

// Share is a view-only link. Shares live in memory only: restarting winstream revokes all of them.
type Share struct {
	ID      string    `json:"id"`
	Screen  int       `json:"screen"` // 0-based
	Expires time.Time `json:"expires"`
	hash    [32]byte
}

type Shares struct {
	mu   sync.Mutex
	list []Share
}

func random(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b) // never fails, see crypto/rand
	return b
}

// Create returns the secret token. Only its hash is kept.
func (s *Shares) Create(screen int, ttl time.Duration, now time.Time) (string, Share) {
	tok := base64.RawURLEncoding.EncodeToString(random(24))
	sh := Share{ID: hex.EncodeToString(random(6)), Screen: screen, Expires: now.Add(ttl), hash: sha256.Sum256([]byte(tok))}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.list = append(s.list, sh)
	return tok, sh
}

func (s *Shares) List(now time.Time) []Share {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.list = slices.DeleteFunc(s.list, func(x Share) bool { return !now.Before(x.Expires) })
	return append([]Share{}, s.list...)
}

func (s *Shares) Revoke(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.list)
	s.list = slices.DeleteFunc(s.list, func(x Share) bool { return x.ID == id })
	return len(s.list) < n
}

func (s *Shares) RevokeAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.list = nil
}

// Find looks up a valid token. Comparing hashes leaks nothing useful about the token.
func (s *Shares) Find(tok string, now time.Time) (Share, bool) {
	h := sha256.Sum256([]byte(tok))
	for _, x := range s.List(now) {
		if x.hash == h {
			return x, true
		}
	}
	return Share{}, false
}

// FromRequest returns the share a guest is using.
func (s *Shares) FromRequest(r *http.Request) (Share, bool) {
	c, err := r.Cookie(ViewCookie)
	if err != nil {
		return Share{}, false
	}
	return s.Find(c.Value, time.Now())
}
