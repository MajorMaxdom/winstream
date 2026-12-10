package httpserver

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReloader(t *testing.T) {
	dir, other := t.TempDir(), t.TempDir()
	for _, d := range []string{dir, other} {
		if _, _, err := SelfSigned(d); err != nil {
			t.Fatal(err)
		}
	}
	cert, key := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	r, err := NewReloader(cert, key, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	get := func() []byte {
		r.checked = time.Time{}
		c, err := r.Get(nil)
		if err != nil {
			t.Fatal(err)
		}
		return c.Certificate[0]
	}
	replace := func(name string) {
		b, _ := os.ReadFile(filepath.Join(other, name))
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		later := time.Now().Add(time.Minute)
		_ = os.Chtimes(p, later, later)
	}
	old := get()
	replace("cert.pem") // does not match the key yet
	if !bytes.Equal(get(), old) {
		t.Error("half replaced certificate in use")
	}
	replace("key.pem")
	if bytes.Equal(get(), old) {
		t.Error("new certificate not loaded")
	}
}
