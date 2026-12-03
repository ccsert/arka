package webhooks

import (
	"context"
	"crypto/tls"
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
	err := validateDestination(raw, allowPrivate)
	if errors.Is(err, errWebhookNetworkPolicy) {
		return domain.InvalidInput(domain.WebhookErrorNetworkPolicy)
	}
	return err
}

var errWebhookNetworkPolicy = errors.New("webhook destination blocked by network policy")

func validateDestination(raw string, allowPrivate bool) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || strings.Contains(raw, "#") {
		return domain.InvalidInput("webhook URL must be HTTP or HTTPS with a hostname and without user information or a fragment")
	}
	host := u.Hostname()
	if ip, err := netip.ParseAddr(host); err == nil {
		if !allowedIP(ip, allowPrivate) {
			return errWebhookNetworkPolicy
		}
	} else if !allowPrivate && isLocalhost(host) {
		return errWebhookNetworkPolicy
	}
	return nil
}

func isLocalhost(host string) bool {
	host = strings.TrimRight(strings.ToLower(host), ".")
	return host == "localhost" || strings.HasSuffix(host, ".localhost")
}

var (
	awsMetadata     = netip.MustParsePrefix("fd00:ec2::/32")
	alibabaMetadata = netip.MustParseAddr("100.100.100.200")
)

func allowedIP(ip netip.Addr, allowPrivate bool) bool {
	if !ip.IsValid() || ip.Zone() != "" {
		return false
	}
	ip = ip.Unmap()
	if ip.IsLinkLocalUnicast() || ip.IsUnspecified() || ip.IsMulticast() || awsMetadata.Contains(ip) || ip == alibabaMetadata {
		return false
	}
	return netpolicy.IsPublicIP(ip) || allowPrivate && (ip.IsPrivate() || ip.IsLoopback())
}

// newSafeHTTPClient uses direct, policy-checked connections and disables redirects.
func newSafeHTTPClient(allowPrivate bool) *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		DialContext:         guardedDial(allowPrivate, net.DefaultResolver.LookupNetIP, dialer.DialContext),
		ForceAttemptHTTP2:   true,
		MaxIdleConns:        100,
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 5 * time.Second,
	}
	return &http.Client{
		Transport:     transport,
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
			return nil, errWebhookNetworkPolicy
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
			return nil, &net.DNSError{Err: "no addresses", Name: host}
		}
		for _, candidate := range ips {
			if !allowedIP(candidate, allowPrivate) {
				return nil, errWebhookNetworkPolicy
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

// classifyRequestError uses error types only. Error text can include the
// request URL or values originating in a receiver response.
func classifyRequestError(err error) string {
	var netErr net.Error
	var dnsErr *net.DNSError
	var certErr *tls.CertificateVerificationError
	var tlsErr tls.RecordHeaderError
	var alertErr tls.AlertError
	switch {
	case errors.Is(err, errWebhookNetworkPolicy):
		return domain.WebhookErrorNetworkPolicy
	case errors.Is(err, context.Canceled):
		return domain.WebhookErrorCanceled
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return domain.WebhookErrorTimeout
	case errors.As(err, &dnsErr):
		return domain.WebhookErrorDNS
	case errors.As(err, &certErr), errors.As(err, &tlsErr), errors.As(err, &alertErr):
		return domain.WebhookErrorTLS
	default:
		return domain.WebhookErrorNetwork
	}
}
