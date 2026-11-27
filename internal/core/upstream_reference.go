package core

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

var sharedAddressSpace = netip.MustParsePrefix("100.64.0.0/10")
var publicUpstreamTransport = &http.Transport{
	DialContext:         dialPublicUpstream,
	TLSHandshakeTimeout: 10 * time.Second,
	IdleConnTimeout:     30 * time.Second,
}

func dialPublicUpstream(ctx context.Context, network, addr string) (net.Conn, error) {
	dialer := net.Dialer{Timeout: 10 * time.Second}
	return dialPublicTargets(ctx, network, addr, dialer.DialContext)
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
		if !ip.IsGlobalUnicast() || ip.IsPrivate() || sharedAddressSpace.Contains(ip) {
			continue
		}
		conn, err := dial(ctx, network, net.JoinHostPort(ip.String(), port))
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
	sameOrigin := origin.Scheme == target.Scheme && strings.EqualFold(origin.Host, target.Host)
	copy := *client
	if !sameOrigin {
		if target.Scheme != "https" {
			return "", nil, false, domain.UpstreamError("cross-origin upstream downloads require HTTPS", nil)
		}
		copy.Jar = nil
	}
	copy.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 || req.URL.User != nil || req.URL.Scheme != target.Scheme || !strings.EqualFold(req.URL.Host, target.Host) {
			return errors.New("upstream download redirected outside its origin")
		}
		return nil
	}
	return target.String(), &copy, sameOrigin, nil
}
