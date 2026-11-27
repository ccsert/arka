package core

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"

	"github.com/ccsert/arka/internal/domain"
)

const caBundleEnv = "ARKA_TLS_CA_CERTIFICATES"

var outboundRoots = sync.OnceValues(LoadOutboundTLS)

// ValidateOutboundTLS loads and validates the trust bundle once before serving requests.
func ValidateOutboundTLS() error {
	_, err := outboundRoots()
	return err
}

// LoadOutboundTLS validates the optional bundle without mutating the process-wide trust store.
func LoadOutboundTLS() (*x509.CertPool, error) {
	filename, set := os.LookupEnv(caBundleEnv)
	if !set {
		return nil, nil
	}
	data, err := os.ReadFile(filename)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", caBundleEnv, err)
	}
	roots, err := x509.SystemCertPool()
	if err != nil {
		return nil, fmt.Errorf("load system roots: %w", err)
	}
	const begin = "-----BEGIN CERTIFICATE-----"
	for count := 0; ; count++ {
		data = bytes.TrimSpace(data)
		if len(data) == 0 && count > 0 {
			return roots, nil
		}
		block, rest := pem.Decode(data)
		if !bytes.HasPrefix(data, []byte(begin)) || block == nil || block.Type != "CERTIFICATE" || len(block.Headers) > 0 || bytes.Count(data[:len(data)-len(rest)], []byte("-----BEGIN ")) != 1 {
			return nil, fmt.Errorf("%s: invalid certificate PEM block %d", caBundleEnv, count+1)
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("%s: invalid certificate %d: %w", caBundleEnv, count+1, err)
		}
		roots.AddCert(cert)
		data = rest
	}
}

func normalizeHost(host string) string { return strings.ToLower(strings.TrimSuffix(host, ".")) }

func validateHostPatterns(rules []string, anyPublic bool) error {
	if len(rules) > 64 {
		return domain.InvalidInput("at most 64 outbound host rules are permitted")
	}
	for _, pattern := range rules {
		if anyPublic && pattern == "*" {
			continue
		}
		host := normalizeHost(pattern)
		wildcard := strings.HasPrefix(host, "*.")
		host = strings.TrimPrefix(host, "*.")
		if !wildcard && net.ParseIP(host) != nil {
			continue
		}
		if wildcard && (!strings.Contains(host, ".") || net.ParseIP(host) != nil) {
			return domain.InvalidInput("invalid outbound wildcard host")
		}
		if len(host) > 253 {
			return domain.InvalidInput("invalid outbound hostname")
		}
		for _, part := range strings.Split(host, ".") {
			if len(part) == 0 || len(part) > 63 || part[0] == '-' || part[len(part)-1] == '-' {
				return domain.InvalidInput("invalid outbound host rule")
			}
			for _, c := range part {
				if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
					return domain.InvalidInput("outbound rules require ASCII DNS names or leading *. wildcards")
				}
			}
		}
	}
	return nil
}

func matchesHost(rules []string, host string, anyPublic bool) bool {
	host = normalizeHost(host)
	for _, rule := range rules {
		rule = normalizeHost(rule)
		if rule == "*" && anyPublic || rule == host || strings.HasPrefix(rule, "*.") && strings.HasSuffix(host, rule[1:]) {
			return true
		}
	}
	return false
}

func sameOrigin(a, b *url.URL) bool {
	port := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		if u.Scheme == "https" {
			return "443"
		}
		return "80"
	}
	return a.Scheme == b.Scheme && strings.EqualFold(a.Hostname(), b.Hostname()) && port(a) == port(b)
}

func rejectOutbound(target *url.URL, why string) error {
	slog.Warn("upstream request denied", "scheme", target.Scheme, "host", target.Hostname(), "reason", why)
	return domain.UpstreamError(why, nil)
}

func redirectPolicy(rules []string, req *http.Request, via []*http.Request) error {
	if len(via) == 0 || len(via) >= 10 || req.URL.User != nil {
		return rejectOutbound(req.URL, "invalid upstream redirect or redirect limit exceeded")
	}
	prev := via[len(via)-1]
	if sameOrigin(prev.URL, req.URL) {
		return nil
	}
	if req.URL.Scheme != "https" {
		return rejectOutbound(req.URL, "cross-origin redirects require HTTPS")
	}
	contentRead := via[0].Method == http.MethodGet || via[0].Method == http.MethodHead
	if !matchesHost(rules, req.URL.Hostname(), contentRead) {
		return rejectOutbound(req.URL, "redirect host is not allowed")
	}
	if !contentRead && (req.Body != nil || req.GetBody != nil) {
		return rejectOutbound(req.URL, "cannot forward an upstream request body across origins")
	}
	return nil
}

// Keep origin cookies available to authenticated private registries without
// allowing a CDN to set cookies on a parent domain in the origin's jar.
type originJar struct {
	origin *url.URL
	jar    http.CookieJar
}

func (j originJar) Cookies(u *url.URL) []*http.Cookie {
	if !sameOrigin(j.origin, u) {
		return nil
	}
	return j.jar.Cookies(u)
}
func (j originJar) SetCookies(u *url.URL, cookies []*http.Cookie) {
	if sameOrigin(j.origin, u) {
		j.jar.SetCookies(u, cookies)
	}
}
