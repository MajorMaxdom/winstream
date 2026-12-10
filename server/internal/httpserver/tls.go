package httpserver

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// SelfSigned lädt oder erzeugt ein selbstsigniertes Zertifikat in dir (cert.pem, key.pem)
// für localhost, den Rechnernamen und alle lokalen IP-Adressen.
func SelfSigned(dir string) (tls.Certificate, string, error) {
	certPath, keyPath := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if c, err := tls.LoadX509KeyPair(certPath, keyPath); err == nil {
		return c, certPath, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return tls.Certificate{}, "", err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	host, _ := os.Hostname()
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: "winstream " + host},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().AddDate(5, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{"localhost"},
	}
	if host != "" {
		tmpl.DNSNames = append(tmpl.DNSNames, host)
	}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && !ipn.IP.IsLinkLocalUnicast() {
				tmpl.IPAddresses = append(tmpl.IPAddresses, ipn.IP)
			}
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	kb, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		return tls.Certificate{}, "", err
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), 0o600); err != nil {
		return tls.Certificate{}, "", err
	}
	c, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return c, "", fmt.Errorf("erzeugtes Zertifikat laden: %w", err)
	}
	return c, certPath, nil
}

// Reloader serves a certificate from files and picks up a renewed one without a restart. If the new files are
// unusable (for example only half written), the previous certificate stays in use.
type Reloader struct {
	cert, key string
	log       *slog.Logger

	mu      sync.Mutex
	cur     *tls.Certificate
	stamp   [2]time.Time
	checked time.Time
}

const reloadEvery = 30 * time.Second

func NewReloader(cert, key string, log *slog.Logger) (*Reloader, error) {
	r := &Reloader{cert: cert, key: key, log: log}
	c, err := tls.LoadX509KeyPair(cert, key)
	if err != nil {
		return nil, err
	}
	r.cur, r.stamp, r.checked = &c, r.stamps(), time.Now()
	return r, nil
}

func (r *Reloader) stamps() (t [2]time.Time) {
	for i, p := range []string{r.cert, r.key} {
		if st, err := os.Stat(p); err == nil {
			t[i] = st.ModTime()
		}
	}
	return
}

func (r *Reloader) Get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if time.Since(r.checked) < reloadEvery {
		return r.cur, nil
	}
	r.checked = time.Now()
	if st := r.stamps(); st != r.stamp {
		c, err := tls.LoadX509KeyPair(r.cert, r.key)
		if err != nil { // keep the old stamp and try again
			r.log.Warn("new certificate not usable, keeping the previous one", "err", err)
			return r.cur, nil
		}
		r.cur, r.stamp = &c, st
		r.log.Info("certificate reloaded", "file", r.cert)
	}
	return r.cur, nil
}
