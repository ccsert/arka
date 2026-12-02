package auth

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/netpolicy"
)

func loopbackOIDCHost(host string) bool {
	ip, _ := netip.ParseAddr(host)
	return ip.Unmap().IsLoopback() || strings.EqualFold(strings.TrimSuffix(host, "."), "localhost")
}

func loopbackOIDCIssuer(issuer string) bool {
	u, err := url.Parse(issuer)
	return err == nil && loopbackOIDCHost(u.Hostname())
}

func validOIDCEndpoint(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Hostname() == "" || u.Fragment != "" {
		return false
	}
	return u.Scheme == "https" || (u.Scheme == "http" && loopbackOIDCHost(u.Hostname()))
}

func validWorkloadOIDCEndpoint(issuer, endpoint string) bool {
	if !validOIDCEndpoint(endpoint) {
		return false
	}
	u, _ := url.Parse(endpoint)
	if loopbackOIDCHost(u.Hostname()) {
		return loopbackOIDCIssuer(issuer)
	}
	ip, err := netip.ParseAddr(u.Hostname())
	return u.Scheme == "https" && (err != nil || allowedOIDCIP(ip, false))
}

var azurePlatformIP = netip.MustParseAddr("168.63.129.16")

func allowedOIDCIP(ip netip.Addr, loopback bool) bool {
	ip = ip.Unmap()
	return (loopback && ip.IsLoopback() && ip.Zone() == "") ||
		(ip != azurePlatformIP && netpolicy.IsPublicIP(ip))
}

func newWorkloadOIDCHTTPClient(base *http.Client, allowLoopback bool) *http.Client {
	client := *base
	transport, ok := base.Transport.(*http.Transport)
	if !ok || transport == nil {
		transport = http.DefaultTransport.(*http.Transport)
	}
	transport = transport.Clone()
	// Proxies and TLS-specific dial hooks can resolve the hostname again or
	// bypass the guarded connection entirely.
	transport.Proxy = nil
	transport.DialTLS = nil
	transport.DialTLSContext = nil
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		return dialOIDCTarget(ctx, network, address, allowLoopback, net.DefaultResolver.LookupNetIP, dialer.DialContext)
	}
	client.Transport = transport
	client.CheckRedirect = oidcNoRedirect
	return &client
}

func dialOIDCTarget(ctx context.Context, network, address string, allowLoopback bool,
	lookup func(context.Context, string, string) ([]netip.Addr, error),
	dial func(context.Context, string, string) (net.Conn, error),
) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	var addresses []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		addresses = []netip.Addr{ip}
	} else {
		addresses, err = lookup(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
	}
	for _, ip := range addresses {
		if !allowedOIDCIP(ip, allowLoopback && loopbackOIDCHost(host)) {
			return nil, errors.New("OIDC outbound address denied")
		}
	}
	var dialErr error
	for _, ip := range addresses {
		// Pin the checked address for the TCP dial. HTTP and TLS still use the
		// configured hostname for Host and certificate verification.
		conn, err := dial(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		if err == nil {
			return conn, nil
		}
		dialErr = err
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	if dialErr != nil {
		return nil, dialErr
	}
	return nil, errors.New("no resolved OIDC address")
}

func oidcNoRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

func validBrowserOIDCEndpoint(issuer, endpoint string) bool {
	if !validOIDCEndpoint(endpoint) {
		return false
	}
	u, _ := url.Parse(endpoint)
	if u.Scheme == "http" {
		return loopbackOIDCIssuer(issuer) && loopbackOIDCHost(u.Hostname())
	}
	return true
}

func (key discoveryKey) validEndpoint(endpoint string) bool {
	if key.workload {
		return validWorkloadOIDCEndpoint(key.issuer, endpoint)
	}
	return validBrowserOIDCEndpoint(key.issuer, endpoint)
}

func (s *OIDCService) oidcClient(issuer string, workload bool) *http.Client {
	if !workload {
		return s.httpClient
	}
	if loopbackOIDCIssuer(issuer) {
		return s.workloadLoopbackClient
	}
	return s.workloadClient
}
