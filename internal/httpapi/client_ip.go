package httpapi

import (
	"net/http"
	"net/netip"
	"slices"
	"strings"
)

func parseClientIP(value string) netip.Addr {
	value = strings.TrimSpace(value)
	ip, err := netip.ParseAddr(value)
	if err != nil {
		addr, err := netip.ParseAddrPort(value)
		if err != nil {
			return netip.Addr{}
		}
		ip = addr.Addr()
	}
	if ip.Zone() != "" {
		return netip.Addr{}
	}
	return ip.Unmap()
}

func clientIP(r *http.Request, trusted []netip.Prefix) string {
	peer := parseClientIP(r.RemoteAddr)
	if !peer.IsValid() {
		return ""
	}
	contains := func(ip netip.Addr) bool {
		return slices.ContainsFunc(trusted, func(prefix netip.Prefix) bool { return prefix.Contains(ip) })
	}
	if !contains(peer) {
		return peer.String()
	}
	forwarded := r.Header.Values("X-Forwarded-For")
	if len(forwarded) == 0 {
		if real := r.Header.Values("X-Real-IP"); len(real) == 1 {
			if ip := parseClientIP(real[0]); ip.IsValid() {
				return ip.String()
			}
		}
		return peer.String()
	}
	// An invalid hop breaks the chain of trust. Never skip it to use a
	// client-supplied address further left, or fall back to a different header.
	for line := len(forwarded) - 1; line >= 0; line-- {
		hops := strings.Split(forwarded[line], ",")
		for i := len(hops) - 1; i >= 0; i-- {
			ip := parseClientIP(hops[i])
			if !ip.IsValid() {
				return peer.String()
			}
			peer = ip
			if !contains(peer) {
				return peer.String()
			}
		}
	}
	return peer.String()
}

func isTrustedProxyPeer(r *http.Request, trusted []netip.Prefix) bool {
	peer := parseClientIP(r.RemoteAddr)
	return peer.IsValid() && slices.ContainsFunc(trusted, func(prefix netip.Prefix) bool { return prefix.Contains(peer) })
}
