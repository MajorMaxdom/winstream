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
	"strings"
	"sync"
	"time"
)

// SelfSigner makes its own small certificate authority (ca.pem, 10 years) and with it the server certificate
// (cert.pem, 800 days). A client trusts ca.pem once; the server certificate is renewed by itself before it expires
// and when the computer gets a new address, without anything to do on the clients. Apple accepts server
// certificates for at most 825 days, and iOS only offers certificate authorities for full trust.
//
// The authority can only sign for localhost, this computer's name and private addresses (name constraints):
// whoever steals ca-key.pem cannot impersonate other websites with it.
type SelfSigner struct {
	dir string
	log *slog.Logger

	mu      sync.Mutex
	ca      *x509.Certificate
	caKey   *ecdsa.PrivateKey
	cur     *tls.Certificate
	checked time.Time
}

const (
	leafDays   = 800
	renewAhead = 30 * 24 * time.Hour
	checkEvery = time.Hour
)

func NewSelfSigner(dir string, log *slog.Logger) (*SelfSigner, error) {
	s := &SelfSigner{dir: dir, log: log}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := s.loadCA(); err != nil {
		return nil, err
	}
	if err := s.refresh(); err != nil {
		return nil, err
	}
	return s, nil
}

// CA returns the certificate authority in DER, for clients to trust.
func (s *SelfSigner) CA() []byte { return s.ca.Raw }

// CAPath is the file clients can copy.
func (s *SelfSigner) CAPath() string { return filepath.Join(s.dir, "ca.pem") }

func (s *SelfSigner) Get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Since(s.checked) >= checkEvery {
		if err := s.refresh(); err != nil {
			s.log.Error("server certificate not renewed, keeping the previous one", "err", err)
		}
	}
	return s.cur, nil
}

func hostName() string {
	h, _ := os.Hostname()
	return strings.ToLower(h)
}

// localIPs are the addresses the certificate is for: private and loopback only, the authority signs nothing else.
func localIPs() []net.IP {
	ips := []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP.IsPrivate() {
				ips = append(ips, ipn.IP)
			}
		}
	}
	return ips
}

func mustCIDR(s string) *net.IPNet { _, n, _ := net.ParseCIDR(s); return n }

func writePEM(path, typ string, der []byte, mode os.FileMode) error {
	tmp := path + ".new"
	if err := os.WriteFile(tmp, pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der}), mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readPEM(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	p, _ := pem.Decode(b)
	if p == nil {
		return nil, fmt.Errorf("%s: no PEM", path)
	}
	return p.Bytes, nil
}

func (s *SelfSigner) loadCA() error {
	certPath, keyPath := s.CAPath(), filepath.Join(s.dir, "ca-key.pem")
	if der, err := readPEM(certPath); err == nil {
		if kder, err := readPEM(keyPath); err == nil {
			ca, err1 := x509.ParseCertificate(der)
			key, err2 := x509.ParseECPrivateKey(kder)
			if err1 == nil && err2 == nil && time.Until(ca.NotAfter) > leafDays*24*time.Hour {
				s.ca, s.caKey = ca, key
				return nil
			}
		}
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	host := hostName()
	dns := []string{"localhost"}
	if host != "" {
		dns = append(dns, host)
	}
	tmpl := &x509.Certificate{
		SerialNumber:                serial(),
		Subject:                     pkix.Name{CommonName: "winstream " + host, Organization: []string{"winstream"}},
		NotBefore:                   time.Now().Add(-time.Hour),
		NotAfter:                    time.Now().AddDate(10, 0, 0),
		KeyUsage:                    x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid:       true,
		IsCA:                        true,
		MaxPathLenZero:              true,
		PermittedDNSDomainsCritical: true,
		PermittedDNSDomains:         dns,
		PermittedIPRanges: []*net.IPNet{mustCIDR("10.0.0.0/8"), mustCIDR("172.16.0.0/12"), mustCIDR("192.168.0.0/16"),
			mustCIDR("127.0.0.0/8"), mustCIDR("fc00::/7"), mustCIDR("::1/128")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return err
	}
	kder, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return err
	}
	if err := writePEM(keyPath, "EC PRIVATE KEY", kder, 0o600); err != nil {
		return err
	}
	if err := writePEM(certPath, "CERTIFICATE", der, 0o644); err != nil {
		return err
	}
	s.caKey = key
	s.ca, err = x509.ParseCertificate(der)
	s.log.Info("new certificate authority: clients have to trust it once", "file", certPath)
	return err
}

func serial() *big.Int {
	n, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	return n
}

// refresh keeps the server certificate if it is from this authority, covers the name and every current address
// and does not expire soon. Otherwise it makes a new one. Called with s.mu held (or before serving).
func (s *SelfSigner) refresh() error {
	s.checked = time.Now()
	certPath, keyPath := filepath.Join(s.dir, "cert.pem"), filepath.Join(s.dir, "key.pem")
	host, ips := hostName(), localIPs()
	if c, err := tls.LoadX509KeyPair(certPath, keyPath); err == nil {
		leaf, err := x509.ParseCertificate(c.Certificate[0])
		if err == nil && s.covers(leaf, host, ips) {
			if s.cur == nil {
				c.Certificate = append(c.Certificate[:1], s.ca.Raw)
				s.cur = &c
			}
			return nil
		}
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial(),
		Subject:               pkix.Name{CommonName: "winstream " + host},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(leafDays * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{"localhost"},
		IPAddresses:           ips,
	}
	if host != "" {
		tmpl.DNSNames = append(tmpl.DNSNames, host)
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, s.ca, &key.PublicKey, s.caKey)
	if err != nil {
		return err
	}
	kder, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return err
	}
	// Key first: until both are written, the old pair is still in use (and fits together on the next start).
	if err := writePEM(keyPath, "EC PRIVATE KEY", kder, 0o600); err != nil {
		return err
	}
	if err := writePEM(certPath, "CERTIFICATE", der, 0o644); err != nil {
		return err
	}
	s.cur = &tls.Certificate{Certificate: [][]byte{der, s.ca.Raw}, PrivateKey: key}
	s.log.Info("server certificate made", "file", certPath, "until", tmpl.NotAfter.Format("2006-01-02"), "addresses", len(ips))
	return nil
}

func (s *SelfSigner) covers(leaf *x509.Certificate, host string, ips []net.IP) bool {
	pool := x509.NewCertPool()
	pool.AddCert(s.ca)
	if time.Until(leaf.NotAfter) < renewAhead {
		return false
	}
	names := []string{"localhost"}
	if host != "" {
		names = append(names, host)
	}
	for _, ip := range ips {
		names = append(names, ip.String())
	}
	for _, n := range names {
		if _, err := leaf.Verify(x509.VerifyOptions{DNSName: n, Roots: pool}); err != nil {
			return false
		}
	}
	return true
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
