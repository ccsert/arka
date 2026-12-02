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
)

const defaultEndpoint = "https://storage.googleapis.com"

type Config struct {
	Bucket             string `json:"bucket"`
	Prefix             string `json:"prefix,omitempty"`
	Endpoint           string `json:"endpoint,omitempty"`
	AuthMode           string `json:"authMode"`
	ServiceAccountJSON string `json:"serviceAccountJson,omitempty"`
}

var (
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
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery ||
		strings.Contains(value, "#") || strings.HasSuffix(u.Host, ":") {
		return nil, errors.New("invalid endpoint URL")
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return nil, errors.New("invalid endpoint port")
		}
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && loopback(u.Hostname())) {
		return nil, errors.New("endpoint requires HTTPS outside a loopback emulator")
	}
	return u, nil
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
	u, err := secureURL(endpoint)
	if err != nil {
		return nil, "", err
	}
	// Accept a fixed base path for gateways and emulators. Give the same
	// physical location one identity, independent of URL escape spelling.
	u.Path = strings.TrimRight(u.Path, "/")
	if u.Path != "" {
		for part := range strings.SplitSeq(strings.TrimPrefix(u.Path, "/"), "/") {
			if !prefixSegment.MatchString(part) {
				return nil, "", errors.New("invalid GCS endpoint base path")
			}
		}
	}
	u.RawPath = ""
	normalized, err := url.Parse(spi.BlobEndpointIdentity(u))
	if err != nil {
		return nil, "", errors.New("invalid GCS endpoint")
	}
	return normalized, prefix, nil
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
	return spi.BlobBackendIdentity("gcs", spi.BlobEndpointIdentity(endpoint), bucket, prefix)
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
	s := &Store{endpoint: endpoint, bucket: cfg.Bucket, prefix: prefix, client: storageHTTPClient}
	if loopback(endpoint.Hostname()) {
		s.client = localHTTPClient
	}
	switch cfg.AuthMode {
	case "service_account_json":
		account, err := parseServiceAccount(cfg.ServiceAccountJSON)
		if err != nil {
			return nil, err
		}
		s.tokens = newTokenCache(account.fetchToken)
		return &signedStore{Store: s, account: account}, nil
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
				conn, err := dialer.DialContext(ctx, network, net.JoinHostPort("127.0.0.1", port))
				if err == nil {
					return conn, nil
				}
				host = "::1"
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
