package httpserver

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// realIP replaces RemoteAddr with the client address from X-Forwarded-For, but only if the connection comes from
// a trusted proxy (Caddy). Otherwise anybody in the LAN could forge their address and get around the waiting
// time after failed attempts. The last address that is not a trusted proxy counts: everything to the left of
// it was written by the client itself.
func realIP(next http.Handler, trusted []netip.Prefix) http.Handler {
	if len(trusted) == 0 {
		return next
	}
	isTrusted := func(ip netip.Addr) bool {
		for _, p := range trusted {
			if p.Contains(ip) {
				return true
			}
		}
		return false
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peer, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil || !isTrusted(peer.Addr().Unmap().WithZone("")) {
			next.ServeHTTP(w, r)
			return
		}
		hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
		for i := len(hops) - 1; i >= 0; i-- {
			ip, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
			if err != nil {
				break
			}
			ip = ip.Unmap().WithZone("")
			if !isTrusted(ip) {
				r2 := *r // shallow copy: the server's request stays unchanged
				// The port belongs to the proxy's connection and tells several windows apart in the log.
				_, port, _ := net.SplitHostPort(r.RemoteAddr)
				r2.RemoteAddr = net.JoinHostPort(ip.String(), port)
				r = &r2
				break
			}
		}
		next.ServeHTTP(w, r)
	})
}
