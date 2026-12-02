// Package gcs implements content-addressed Cloud Storage using the JSON and XML APIs.
package gcs

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/internal/storage/gcslocation"
)

const defaultEndpoint = gcslocation.XMLOrigin

type Config struct {
	Bucket             string `json:"bucket"`
	Prefix             string `json:"prefix,omitempty"`
	Endpoint           string `json:"endpoint,omitempty"`
	PublicEndpoint     string `json:"publicEndpoint,omitempty"`
	AuthMode           string `json:"authMode"`
	ServiceAccountJSON string `json:"serviceAccountJson,omitempty"`
}

var (
	dnsLabel      = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
	bucketLabel   = regexp.MustCompile(`^[a-z0-9_-]+$`)
	ipv4Name      = regexp.MustCompile(`^[0-9]+(\.[0-9]+){3}$`)
	prefixSegment = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]*$`)
)

func validBucket(name string) bool {
	if len(name) < 3 || len(name) > 222 || strings.HasPrefix(name, "goog") ||
		strings.Contains(strings.ReplaceAll(name, "0", "o"), "google") || ipv4Name.MatchString(name) ||
		!alphaNumeric(name[0]) || !alphaNumeric(name[len(name)-1]) {
		return false
	}
	for label := range strings.SplitSeq(name, ".") {
		if len(label) > 63 || !bucketLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func alphaNumeric(b byte) bool { return b >= 'a' && b <= 'z' || b >= '0' && b <= '9' }

func secureURL(value string) (*url.URL, error) {
	u, err := url.Parse(value)
	if err != nil || !validHostname(u.Hostname()) || u.User != nil || u.RawQuery != "" || u.ForceQuery ||
		strings.Contains(value, "#") || strings.HasSuffix(u.Host, ":") {
		return nil, errors.New("invalid endpoint URL")
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return nil, errors.New("invalid endpoint port")
		}
		u.Host = net.JoinHostPort(u.Hostname(), strconv.FormatUint(n, 10))
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && loopback(u.Hostname())) {
		return nil, errors.New("endpoint requires HTTPS outside a loopback emulator")
	}
	return u, nil
}

func validHostname(host string) bool {
	if net.ParseIP(host) != nil {
		return true
	}
	host = strings.TrimSuffix(host, ".")
	if len(host) > 253 {
		return false
	}
	for label := range strings.SplitSeq(host, ".") {
		if !dnsLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func loopback(host string) bool {
	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
}

func storageLocation(cfg Config) (*url.URL, string, error) {
	if !validBucket(cfg.Bucket) {
		return nil, "", errors.New("invalid GCS bucket name")
	}
	prefix := strings.TrimSuffix(cfg.Prefix, "/")
	if len(prefix) > 900 || strings.Contains(prefix, "..") {
		return nil, "", errors.New("invalid GCS prefix")
	}
	if prefix != "" {
		for part := range strings.SplitSeq(prefix, "/") {
			if !prefixSegment.MatchString(part) {
				return nil, "", errors.New("invalid GCS prefix")
			}
		}
	} else if cfg.Prefix != "" {
		return nil, "", errors.New("invalid GCS prefix")
	}
	endpoint := cfg.Endpoint
	if endpoint == "" {
		endpoint = defaultEndpoint
	}
	u, err := storageEndpoint(endpoint)
	return u, prefix, err
}

func storageEndpoint(endpoint string) (*url.URL, error) {
	u, err := secureURL(endpoint)
	if err != nil {
		return nil, err
	}
	// Accept a fixed base path for gateways and emulators. Give the same
	// physical location one identity, independent of URL escape spelling.
	u.Path = strings.TrimRight(u.Path, "/")
	if u.Path != "" {
		for part := range strings.SplitSeq(strings.TrimPrefix(u.Path, "/"), "/") {
			if !prefixSegment.MatchString(part) {
				return nil, errors.New("invalid GCS endpoint base path")
			}
		}
	}
	u.RawPath = ""
	return url.Parse(spi.BlobEndpointIdentity(u))
}

func isOfficialEndpoint(u *url.URL) bool {
	return u.Scheme == "https" && u.Port() == "" && u.Path == "" &&
		(u.Hostname() == gcslocation.XMLHost || u.Hostname() == gcslocation.JSONAliasHost)
}

func BackendIdentity(raw json.RawMessage) string {
	var cfg Config
	if json.Unmarshal(raw, &cfg) != nil {
		return ""
	}
	u, prefix, err := storageLocation(cfg)
	if err != nil {
		return ""
	}
	return backendIdentity(u, cfg.Bucket, prefix)
}

func backendIdentity(endpoint *url.URL, bucket, prefix string) string {
	switch {
	case isOfficialEndpoint(endpoint):
		return gcslocation.Identity(bucket, prefix)
	case loopback(endpoint.Hostname()):
		canonical := *endpoint
		host := "127.0.0.1"
		if ip := net.ParseIP(endpoint.Hostname()); ip != nil {
			host = ip.String()
		}
		switch {
		case endpoint.Port() != "":
			canonical.Host = net.JoinHostPort(host, endpoint.Port())
		case strings.Contains(host, ":"):
			canonical.Host = "[" + host + "]"
		default:
			canonical.Host = host
		}
		return spi.BlobBackendIdentity("gcs", spi.BlobEndpointIdentity(&canonical), bucket, prefix)
	default:
		// An HTTPS gateway may proxy a bucket that another pool addresses
		// directly. Leave its identity unknown so legacy GC preserves bytes.
		return ""
	}
}

func Factory(_ context.Context, raw json.RawMessage) (spi.BlobStore, error) {
	var cfg Config
	if json.Unmarshal(raw, &cfg) != nil {
		return nil, domain.InvalidInput("invalid GCS configuration")
	}
	store, err := New(cfg)
	if err != nil {
		return nil, domain.InvalidInput(err.Error())
	}
	return store, nil
}

func New(cfg Config) (spi.BlobStore, error) {
	endpoint, prefix, err := storageLocation(cfg)
	if err != nil {
		return nil, err
	}
	publicEndpoint := endpoint
	if cfg.PublicEndpoint != "" {
		publicEndpoint, err = storageEndpoint(cfg.PublicEndpoint)
		if err != nil {
			return nil, errors.New("invalid GCS publicEndpoint")
		}
	} else if isOfficialEndpoint(endpoint) && endpoint.Hostname() == gcslocation.JSONAliasHost {
		xmlEndpoint := *endpoint
		xmlEndpoint.Host = gcslocation.XMLHost
		publicEndpoint = &xmlEndpoint
	}
	s := &Store{endpoint: endpoint, bucket: cfg.Bucket, prefix: prefix, client: storageHTTPClient}
	if loopback(endpoint.Hostname()) {
		s.client = localHTTPClient
	}
	switch cfg.AuthMode {
	case "service_account_json":
		account, err := parseServiceAccount([]byte(cfg.ServiceAccountJSON), loopback(endpoint.Hostname()))
		if err != nil {
			return nil, err
		}
		s.tokens = newTokenCache(account.fetchToken)
		return &signedStore{Store: s, account: account, publicEndpoint: publicEndpoint}, nil
	case "adc", "anonymous":
		if cfg.ServiceAccountJSON != "" {
			return nil, errors.New("GCS serviceAccountJson requires service_account_json authentication")
		}
		if cfg.AuthMode == "anonymous" {
			if endpoint.Scheme != "http" || !loopback(endpoint.Hostname()) {
				return nil, errors.New("GCS anonymous authentication requires a loopback HTTP emulator")
			}
			return s, nil
		}
		if !isOfficialEndpoint(endpoint) {
			return nil, errors.New("GCS ADC requires an official Cloud Storage endpoint")
		}
		fetch, err := adcTokenSource()
		if err != nil {
			return nil, err
		}
		s.tokens = newTokenCache(fetch)
		return s, nil
	default:
		return nil, errors.New("unsupported GCS authMode")
	}
}

var (
	storageHTTPClient = newHTTPClient(false, false)
	localHTTPClient   = newHTTPClient(true, true)
	metadataClient    = newHTTPClient(true, false)
)

func newHTTPClient(noProxy, localOnly bool) *http.Client {
	dialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment, DialContext: dialer.DialContext, ForceAttemptHTTP2: true,
		MaxIdleConns: 100, IdleConnTimeout: 90 * time.Second, TLSHandshakeTimeout: 10 * time.Second,
		ExpectContinueTimeout: time.Second, ResponseHeaderTimeout: 30 * time.Second,
	}
	if noProxy {
		transport.Proxy = nil
	}
	if localOnly {
		transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil || !loopback(host) {
				return nil, errors.New("GCS emulator connection requires loopback")
			}
			if strings.EqualFold(host, "localhost") {
				// Keep the dial target aligned with the GC backend identity.
				host = "127.0.0.1"
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(host, port))
		}
	}
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}
