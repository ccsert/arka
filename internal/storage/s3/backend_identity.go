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
	if err != nil {
		return ""
	}
	// Object addressing uses the decoded path and trims its trailing slashes.
	u.Path, u.RawPath = strings.TrimRight(u.Path, "/"), ""
	if endpoint := spi.BlobEndpointIdentity(u); endpoint != "" {
		return spi.BlobBackendIdentity("s3", endpoint, cfg.Bucket)
	}
	return ""
}
