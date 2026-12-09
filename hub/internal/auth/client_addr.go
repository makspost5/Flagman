package auth

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// clientAddr is the address of the client. It starts at the TCP peer and, while that is one
// of the hub's proxies (FLAGMAN_HUB_TRUSTED_PROXIES or FLAGMAN_HUB_REVERSE_PROXIES), steps
// back through X-Forwarded-For from its end: each proxy appends the address it got the request
// from, and whatever comes before the first address no proxy of ours added, anyone can send.
func (s *Service) clientAddr(r *http.Request) string {
	host := peer(r)
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	addr = addr.Unmap().WithZone("")
	var hops []string
	for _, v := range r.Header.Values("X-Forwarded-For") {
		hops = append(hops, strings.Split(v, ",")...)
	}
	for i := len(hops) - 1; i >= 0 && s.isProxy(addr); i-- {
		h := strings.TrimSpace(hops[i])
		if hp, _, err := net.SplitHostPort(h); err == nil {
			h = hp
		} else {
			h = strings.TrimSuffix(strings.TrimPrefix(h, "["), "]")
		}
		next, err := netip.ParseAddr(h)
		if err != nil {
			break
		}
		addr = next.Unmap().WithZone("")
	}
	return addr.String()
}

func (s *Service) isProxy(addr netip.Addr) bool {
	return inPrefixes(s.cfg.TrustedProxies, addr) || inPrefixes(s.cfg.ReverseProxies, addr)
}

// rateKey is what per-address limits count by: the address, or for IPv6 its /64, since one
// host usually holds a whole /64.
func rateKey(addr string) string {
	a, err := netip.ParseAddr(addr)
	if err != nil || !a.Is6() || a.Is4In6() {
		return addr
	}
	p, _ := a.Prefix(64)
	return p.String()
}
