package httpserver

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// realIP ersetzt RemoteAddr durch die Client-Adresse aus X-Forwarded-For, aber nur, wenn die Verbindung von
// einem vertrauten Proxy (Caddy) kommt. Sonst könnte jeder im LAN seine Adresse fälschen und damit die
// Wartezeit nach Fehlversuchen umgehen. Es zählt die letzte Adresse, die kein vertrauter Proxy ist: Alles
// links davon hat der Client selbst geschrieben.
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
				r2 := *r // flache Kopie: Die Anfrage des Servers bleibt unverändert
				// Der Port gehört zur Verbindung des Proxys und unterscheidet im Log mehrere Fenster.
				_, port, _ := net.SplitHostPort(r.RemoteAddr)
				r2.RemoteAddr = net.JoinHostPort(ip.String(), port)
				r = &r2
				break
			}
		}
		next.ServeHTTP(w, r)
	})
}
