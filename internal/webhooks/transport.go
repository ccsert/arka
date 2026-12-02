package webhooks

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
	"github.com/ccsert/arka/internal/netpolicy"
)

// ValidateURL checks the destination without making a DNS lookup.
func ValidateURL(raw string, allowPrivate bool) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || strings.Contains(raw, "#") {
		return domain.InvalidInput("webhook URL must be HTTP or HTTPS with a hostname and without user information or a fragment")
	}
	host := u.Hostname()
	if ip, err := netip.ParseAddr(host); err == nil {
		if !allowedIP(ip, allowPrivate) {
			return domain.InvalidInput("webhook URL points to a blocked network address")
		}
	} else if !allowPrivate && isLocalhost(host) {
		return domain.InvalidInput("webhook URL points to a blocked localhost address")
	}
	return nil
}

func isLocalhost(host string) bool {
	host = strings.TrimRight(strings.ToLower(host), ".")
	return host == "localhost" || strings.HasSuffix(host, ".localhost")
}

var ipv6Metadata = netip.MustParseAddr("fd00:ec2::254")

func allowedIP(ip netip.Addr, allowPrivate bool) bool {
	ip = ip.Unmap()
	return ip.Zone() == "" && ip != ipv6Metadata && (netpolicy.IsPublicIP(ip) || allowPrivate && (ip.IsPrivate() || ip.IsLoopback()))
}

type safeTransport struct {
	*http.Transport
	allowPrivate bool
}

// NewSafeHTTPClient creates a direct HTTP client with IP filtering and redirects disabled.
func NewSafeHTTPClient(allowPrivate bool) *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		DialContext:         guardedDial(allowPrivate, net.DefaultResolver.LookupNetIP, dialer.DialContext),
		ForceAttemptHTTP2:   true,
		MaxIdleConns:        100,
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 5 * time.Second,
	}
	return &http.Client{
		Transport:     &safeTransport{transport, allowPrivate},
		Timeout:       10 * time.Second,
		CheckRedirect: stopWebhookRedirect,
	}
}

func stopWebhookRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// Resolve once and dial vetted IPs directly, keeping the original hostname for TLS.
func guardedDial(allowPrivate bool, lookup func(context.Context, string, string) ([]netip.Addr, error),
	dial func(context.Context, string, string) (net.Conn, error)) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		if !allowPrivate && isLocalhost(host) {
			return nil, errors.New("webhook destination hostname is blocked")
		}
		ip, err := netip.ParseAddr(host)
		ips := []netip.Addr{ip}
		if err != nil {
			ips, err = lookup(ctx, "ip", host)
			if err != nil {
				return nil, err
			}
		}
		if len(ips) == 0 {
			return nil, errors.New("webhook destination has no addresses")
		}
		for _, candidate := range ips {
			if !allowedIP(candidate, allowPrivate) {
				return nil, errors.New("webhook destination resolves to a blocked network address")
			}
		}
		for _, candidate := range ips {
			conn, dialErr := dial(ctx, network, net.JoinHostPort(candidate.Unmap().String(), port))
			if dialErr == nil {
				return conn, nil
			}
			err = dialErr
		}
		return nil, err
	}
}
