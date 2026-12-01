package s3

import (
	"encoding/json"
	"net/url"
	"strings"

	"github.com/ccsert/arka/internal/spi"
)

func BackendIdentity(raw json.RawMessage) string {
	var cfg Config
	if json.Unmarshal(raw, &cfg) != nil || cfg.Bucket == "" {
		return ""
	}
	u, err := url.Parse(strings.TrimRight(cfg.Endpoint, "/"))
	if err != nil || u.Host == "" {
		return ""
	}
	return (&Store{cfg: cfg, baseURL: u}).backendIdentity()
}

func (s *Store) backendIdentity() string {
	// An empty key leaves the exact request host and object path prefix.
	if endpoint := spi.BlobEndpointIdentity(s.objectURL("")); endpoint != "" {
		return spi.BlobBackendIdentity("s3", endpoint)
	}
	return ""
}
