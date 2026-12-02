// Package gcslocation identifies a Cloud Storage object namespace shared by the JSON and XML APIs.
package gcslocation

import (
	"net/url"
	"strings"

	"github.com/ccsert/arka/internal/spi"
)

const (
	XMLHost       = "storage.googleapis.com"
	JSONAliasHost = "www.googleapis.com"
	XMLOrigin     = "https://" + XMLHost
)

func Identity(bucket, prefix string) string {
	return spi.BlobBackendIdentity("gcs", XMLOrigin, bucket, prefix)
}

// XMLIdentity resolves the actual object route, whose bucket may differ from
// the S3 configuration's bucket when the base URL includes a path. The route
// is the URL for an empty key, ending in the slash before the object name.
func XMLIdentity(route *url.URL) (identity string, recognized bool) {
	host := strings.TrimSuffix(strings.ToLower(route.Hostname()), ".")
	bucket, virtual := strings.CutSuffix(host, "."+XMLHost)
	switch {
	case host == XMLHost || host == JSONAliasHost || virtual:
	case strings.HasSuffix(host, "."+JSONAliasHost):
		// This hostname does not identify a supported virtual-hosted XML route.
		return "", true
	default:
		return "", false
	}
	switch route.Scheme {
	case "https":
		if route.Port() != "" && route.Port() != "443" {
			return "", true
		}
	case "http":
		if route.Port() != "" && route.Port() != "80" {
			return "", true
		}
	default:
		return "", true
	}

	prefix := strings.TrimPrefix(route.Path, "/")
	if !virtual {
		var found bool
		bucket, prefix, found = strings.Cut(prefix, "/")
		if !found {
			return "", true
		}
	}
	if bucket == "" {
		return "", true
	}
	return Identity(bucket, strings.TrimSuffix(prefix, "/")), true
}
