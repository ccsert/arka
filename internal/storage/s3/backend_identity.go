package s3

import (
	"encoding/json"
	"net"
	"net/url"
	"regexp"
	"strings"

	"github.com/ccsert/arka/internal/spi"
)

func BackendIdentity(raw json.RawMessage) string {
	store := identityStore(raw)
	if store == nil {
		return ""
	}
	return store.backendIdentity()
}

func BackendAliases(raw json.RawMessage) []string {
	store := identityStore(raw)
	if store == nil {
		return nil
	}
	// Keep the exact physical request route as well as the configured S3
	// namespace. Two differently configured custom endpoints can emit the
	// same URL, and one custom namespace can use either addressing style.
	var aliases []string
	if route := store.requestBackendIdentity(); route != "" {
		aliases = append(aliases, route)
	}
	if namespace := store.namespaceIdentity(store.baseURL.Hostname()); namespace != "" {
		aliases = append(aliases, namespace)
	}
	return aliases
}

func identityStore(raw json.RawMessage) *Store {
	var cfg Config
	if json.Unmarshal(raw, &cfg) != nil || cfg.Bucket == "" {
		return nil
	}
	u, err := url.Parse(strings.TrimRight(cfg.Endpoint, "/"))
	if err != nil || u.Hostname() == "" {
		return nil
	}
	return &Store{cfg: cfg, baseURL: u}
}

func (s *Store) backendIdentity() string {
	if host := canonicalAWSHost(s.baseURL.Hostname()); host != "" {
		return s.namespaceIdentity(host)
	}
	return s.requestBackendIdentity()
}

func (s *Store) requestBackendIdentity() string {
	if endpoint := spi.BlobEndpointIdentity(s.objectURL("")); endpoint != "" {
		return spi.BlobBackendIdentity("s3", endpoint)
	}
	return ""
}

func (s *Store) namespaceIdentity(host string) string {
	endpoint := *s.baseURL
	endpoint.Host = host
	if port := s.baseURL.Port(); port != "" {
		endpoint.Host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		endpoint.Host = "[" + host + "]"
	}
	// Object addressing appends a slash and the key to this decoded path.
	prefix := strings.TrimRight(endpoint.Path, "/")
	endpoint.Path, endpoint.RawPath = "", ""
	if canonical := spi.BlobEndpointIdentity(&endpoint); canonical != "" {
		return spi.BlobBackendIdentity("s3", canonical, s.cfg.Bucket, prefix)
	}
	return ""
}

var awsRegion = regexp.MustCompile(`^[a-z]{2}(?:-[a-z0-9]+)+-[0-9]+$`)

func canonicalAWSHost(host string) string {
	host = strings.ToLower(host)
	if host == "s3.amazonaws.com" {
		return "s3.us-east-1.amazonaws.com"
	}
	for _, suffix := range []string{".amazonaws.com", ".amazonaws.com.cn"} {
		if !strings.HasSuffix(host, suffix) {
			continue
		}
		service := strings.TrimSuffix(host, suffix)
		for _, prefix := range []string{"s3.dualstack.", "s3.", "s3-"} {
			region, ok := strings.CutPrefix(service, prefix)
			if ok && awsRegion.MatchString(region) && strings.HasPrefix(region, "cn-") == (suffix == ".amazonaws.com.cn") {
				return "s3." + region + suffix
			}
		}
	}
	return ""
}
