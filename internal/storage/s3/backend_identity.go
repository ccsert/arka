package s3

import (
	"encoding/json"
	"net"
	"net/url"
	"regexp"
	"strings"

	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/internal/storage/gcslocation"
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
	if _, recognized := managedObjectIdentity(store.objectURL("")); recognized {
		// A managed route already identifies its physical namespace, or
		// must stay unknown. A configured alias could link distinct buckets.
		return nil
	}
	// Custom endpoints can share an exact request route or expose the same
	// configured namespace through either addressing style.
	var aliases []string
	if route := store.requestBackendIdentity(); route != "" {
		aliases = append(aliases, route)
	}
	if namespace := store.customNamespaceIdentity(); namespace != "" {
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
	if identity, recognized := managedObjectIdentity(s.objectURL("")); recognized {
		return identity
	}
	return s.requestBackendIdentity()
}

func managedObjectIdentity(route *url.URL) (string, bool) {
	if identity, recognized := gcslocation.XMLIdentity(route); recognized {
		return identity, true
	}
	return awsObjectIdentity(route)
}

func (s *Store) requestBackendIdentity() string {
	if endpoint := spi.BlobEndpointIdentity(s.objectURL("")); endpoint != "" {
		return spi.BlobBackendIdentity("s3", endpoint)
	}
	return ""
}

func (s *Store) customNamespaceIdentity() string {
	endpoint := *s.baseURL
	host := endpoint.Hostname()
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

var awsObjectHost = regexp.MustCompile(`^(?:(.+)\.)?s3(?:(?:-fips\.(?:dualstack\.)?|\.dualstack\.|[.-])((?:[a-z]{2}|eusc)(?:-[a-z0-9]+)+-[0-9]+))?\.(amazonaws\.com(?:\.cn)?|amazonaws\.eu)$`)

func awsObjectIdentity(u *url.URL) (identity string, recognized bool) {
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	location := awsObjectHost.FindStringSubmatch(host)
	if location == nil {
		// Other AWS S3 surfaces (for example access points) may overlap a
		// bucket but their URL does not tell us which one.
		return "", looksLikeAWSObjectHost(host)
	}

	bucket, region, dnsSuffix := location[1], location[2], location[3]
	partition := awsObjectPartition(region, dnsSuffix)
	scheme, port := strings.ToLower(u.Scheme), u.Port()
	if partition == "" ||
		!(scheme == "http" && (port == "" || port == "80") || scheme == "https" && (port == "" || port == "443")) {
		return "", true
	}
	prefix := strings.TrimPrefix(u.Path, "/")
	if bucket == "" {
		var hasKeyPath bool
		bucket, prefix, hasKeyPath = strings.Cut(prefix, "/")
		if bucket == "" || !hasKeyPath {
			return "", true
		}
	}
	lowerBucket := strings.ToLower(bucket)
	if strings.HasSuffix(lowerBucket, "-s3alias") || strings.HasSuffix(lowerBucket, "--ol-s3") {
		// Access Point / Object Lambda aliases map to an underlying bucket whose
		// name cannot be derived from the request URL alone.
		return "", true
	}
	// General-purpose bucket names are unique in an AWS partition. The
	// legacy global endpoint can route to regional buckets in that partition.
	return spi.BlobBackendIdentity("s3-aws", partition, bucket, prefix), true
}

func awsObjectPartition(region, dnsSuffix string) string {
	switch {
	case strings.HasPrefix(region, "cn-") && dnsSuffix == "amazonaws.com.cn":
		return "aws-cn"
	case strings.HasPrefix(region, "us-gov-") && dnsSuffix == "amazonaws.com":
		return "aws-us-gov"
	case strings.HasPrefix(region, "eusc-") && dnsSuffix == "amazonaws.eu":
		return "aws-eusc"
	case dnsSuffix == "amazonaws.com" && !strings.HasPrefix(region, "cn-") && !strings.HasPrefix(region, "eusc-"):
		return "aws"
	}
	return ""
}

func looksLikeAWSObjectHost(host string) bool {
	for _, suffix := range []string{".amazonaws.com", ".amazonaws.com.cn", ".amazonaws.eu", ".api.aws", ".api.amazonwebservices.com.cn", ".api.amazonwebservices.eu"} {
		if endpoint, ok := strings.CutSuffix(host, suffix); ok {
			for label := range strings.SplitSeq(endpoint, ".") {
				if label == "s3" || strings.HasPrefix(label, "s3-") || strings.HasPrefix(label, "s3express-") {
					return true
				}
			}
		}
	}
	return false
}
