package core

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"

	"github.com/ccsert/arka/internal/domain"
)

// Special-use ranges that IsGlobalUnicast deliberately includes. Exclude
// transition prefixes as well: the embedded IPv4 target may be private.
var specialUpstreamNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001::/32"), netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("3fff::/20"),
}

func publicUpstreamIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" {
		return false
	}
	if ip.Is6() && ip.As16()[0]&0xe0 != 0x20 {
		return false
	}
	for _, reserved := range specialUpstreamNetworks {
		if reserved.Contains(ip) {
			return false
		}
	}
	return true
}

func dialPublicTargets(ctx context.Context, network, addr string, dial func(context.Context, string, string) (net.Conn, error)) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	for _, ip := range addresses {
		ip = ip.Unmap()
		if !publicUpstreamIP(ip) {
			slog.Warn("upstream address denied", "host", host, "reason", "non-public DNS address")
			return nil, errors.New("non-public upstream address denied")
		}
	}
	for _, ip := range addresses {
		conn, err := dial(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		if err == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, errors.New("no reachable public upstream address")
}

func referenceUpstream(client *http.Client, base, reference string) (string, *http.Client, bool, error) {
	origin, err := url.Parse(base)
	if err != nil {
		return "", nil, false, domain.UpstreamError("invalid upstream origin", err)
	}
	target, err := origin.Parse(reference)
	if err != nil || target.User != nil || target.Host == "" || target.Fragment != "" || (target.Scheme != "https" && target.Scheme != "http") {
		return "", nil, false, domain.UpstreamError("invalid upstream download reference", err)
	}
	same := sameOrigin(origin, target)
	copy := *client
	if !same {
		if target.Scheme != "https" {
			return "", nil, false, rejectOutbound(target, "cross-origin upstream downloads require HTTPS")
		}
		copy.Jar = nil
	}
	return target.String(), &copy, same, nil
}
