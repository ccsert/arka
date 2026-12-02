package core

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/netpolicy"
)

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
		if !netpolicy.IsPublicIP(ip) {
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
