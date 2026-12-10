package httpserver

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestRealIP(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("192.168.178.119/32"), netip.MustParsePrefix("172.18.0.0/16")}
	for _, c := range []struct {
		name, remote string
		xff          []string
		want         string
	}{
		{"direct without header", "192.168.178.20:5000", nil, "192.168.178.20:5000"},
		{"direct with forged header", "192.168.178.20:5000", []string{"1.2.3.4"}, "192.168.178.20:5000"},
		{"through Caddy", "192.168.178.119:5000", []string{"192.168.178.225"}, "192.168.178.225:5000"},
		{"IPv4 in IPv6 (Dual-Stack-Listener)", "[::ffff:192.168.178.119]:5000", []string{"192.168.178.225"}, "192.168.178.225:5000"},
		{"client has put an address in front", "192.168.178.119:5000", []string{"1.2.3.4, 192.168.178.225"}, "192.168.178.225:5000"},
		{"several headers", "192.168.178.119:5000", []string{"1.2.3.4", "192.168.178.225"}, "192.168.178.225:5000"},
		{"two proxies", "192.168.178.119:5000", []string{"192.168.178.225, 172.18.0.5"}, "192.168.178.225:5000"},
		{"Caddy without header", "192.168.178.119:5000", nil, "192.168.178.119:5000"},
		{"unreadable entry", "192.168.178.119:5000", []string{"1.2.3.4, nonsense"}, "192.168.178.119:5000"},
		{"IPv6-Client", "192.168.178.119:5000", []string{"fd48::1"}, "[fd48::1]:5000"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/", nil)
			r.RemoteAddr = c.remote
			for _, v := range c.xff {
				r.Header.Add("X-Forwarded-For", v)
			}
			var got string
			realIP(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = r.RemoteAddr }), trusted).
				ServeHTTP(httptest.NewRecorder(), r)
			if got != c.want {
				t.Errorf("RemoteAddr = %q, want %q", got, c.want)
			}
		})
	}
}
