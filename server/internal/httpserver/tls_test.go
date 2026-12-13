package httpserver

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"log/slog"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReloader(t *testing.T) {
	dir, other := t.TempDir(), t.TempDir()
	for _, d := range []string{dir, other} {
		if _, err := NewSelfSigner(d, slog.Default()); err != nil {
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

func TestSelfSigner(t *testing.T) {
	dir := t.TempDir()
	s, err := NewSelfSigner(dir, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.Get(nil)
	if len(c.Certificate) != 2 {
		t.Fatalf("chain of %d certificates, want server and authority", len(c.Certificate))
	}
	leaf, _ := x509.ParseCertificate(c.Certificate[0])
	pool := x509.NewCertPool()
	pool.AddCert(s.ca)
	for _, name := range []string{"localhost", "127.0.0.1", "::1", hostName()} {
		if _, err := leaf.Verify(x509.VerifyOptions{DNSName: name, Roots: pool}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if d := leaf.NotAfter.Sub(leaf.NotBefore); d > 825*24*time.Hour {
		t.Errorf("valid for %v, Apple accepts at most 825 days", d)
	}
	if !s.ca.IsCA || s.ca.NotAfter.Before(time.Now().AddDate(9, 0, 0)) {
		t.Error("authority is not a CA for 10 years")
	}

	// The authority cannot sign for other websites.
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	for _, bad := range []*x509.Certificate{
		{SerialNumber: big.NewInt(2), DNSNames: []string{"example.com"}},
		{SerialNumber: big.NewInt(3), IPAddresses: []net.IP{net.IPv4(8, 8, 8, 8)}},
	} {
		bad.NotBefore, bad.NotAfter = time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
		bad.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		der, err := x509.CreateCertificate(rand.Reader, bad, s.ca, &key.PublicKey, s.caKey)
		if err != nil {
			t.Fatal(err)
		}
		forged, _ := x509.ParseCertificate(der)
		name := "example.com"
		if len(bad.IPAddresses) > 0 {
			name = "8.8.8.8"
		}
		if _, err := forged.Verify(x509.VerifyOptions{DNSName: name, Roots: pool}); err == nil {
			t.Errorf("certificate for %s accepted", name)
		}
	}

	// A restart keeps both; a server certificate that runs out soon is renewed with the same authority.
	again, err := NewSelfSigner(dir, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	c2, _ := again.Get(nil)
	if !bytes.Equal(again.CA(), s.CA()) || !bytes.Equal(c2.Certificate[0], c.Certificate[0]) {
		t.Error("restart made new certificates")
	}
	soon := *leaf
	soon.NotAfter = time.Now().Add(24 * time.Hour)
	der, _ := x509.CreateCertificate(rand.Reader, &soon, s.ca, leaf.PublicKey, s.caKey)
	if err := writePEM(filepath.Join(dir, "cert.pem"), "CERTIFICATE", der, 0o644); err != nil {
		t.Fatal(err)
	}
	again.checked = time.Time{}
	c3, _ := again.Get(nil)
	if bytes.Equal(c3.Certificate[0], der) || !bytes.Equal(again.CA(), s.CA()) {
		t.Error("expiring certificate not renewed, or the authority changed")
	}
	if _, err := tls.LoadX509KeyPair(filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")); err != nil {
		t.Errorf("renewed files do not fit together: %v", err)
	}
}

// Before 1.3.0 the certificate was self-signed without an authority: it is replaced.
func TestSelfSignerReplacesOldCertificate(t *testing.T) {
	dir := t.TempDir()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"localhost"}, NotBefore: time.Now(), NotAfter: time.Now().AddDate(5, 0, 0)}
	der, _ := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	kder, _ := x509.MarshalECPrivateKey(key)
	_ = writePEM(filepath.Join(dir, "cert.pem"), "CERTIFICATE", der, 0o644)
	_ = writePEM(filepath.Join(dir, "key.pem"), "EC PRIVATE KEY", kder, 0o600)
	s, err := NewSelfSigner(dir, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.Get(nil)
	if bytes.Equal(c.Certificate[0], der) {
		t.Error("old certificate still in use")
	}
}
