package config

import (
	"encoding/json"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

type DistributionHostRoute struct {
	Host            string `json:"host"`
	ReadRepository  string `json:"readRepository"`
	WriteRepository string `json:"writeRepository,omitempty"`
}

type DistributionHostRoutes map[string]DistributionHostRoute

var (
	distributionHostLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	distributionRepoName  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)
)

// DistributionAuthority validates an HTTP authority and returns a port-independent
// routing key and a canonical authority for external URLs.
func DistributionAuthority(raw string) (key, authority string, ok bool) {
	u, err := url.Parse("http://" + raw)
	if err != nil || u.Host != raw || raw == "" || strings.HasSuffix(raw, ":") {
		return "", "", false
	}
	host := strings.ToLower(u.Hostname())
	if strings.HasPrefix(raw, "[") {
		ip, err := netip.ParseAddr(host)
		if err != nil || !ip.Is6() || ip.Zone() != "" {
			return "", "", false
		}
		host = ip.String()
		authority = "[" + host + "]"
	} else {
		if len(host) > 253 {
			return "", "", false
		}
		for label := range strings.SplitSeq(strings.TrimSuffix(host, "."), ".") {
			if !distributionHostLabel.MatchString(label) {
				return "", "", false
			}
		}
		authority = host
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return "", "", false
		}
		authority += ":" + strconv.FormatUint(n, 10)
	}
	return strings.TrimSuffix(host, "."), authority, true
}

func loadDistributionHostRoutes(raw string) (DistributionHostRoutes, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var entries []DistributionHostRoute
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&entries); err != nil {
		return nil, fmt.Errorf("invalid ARKA_OCI_HOST_ROUTES: %w", err)
	}
	if entries == nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
		return nil, fmt.Errorf("ARKA_OCI_HOST_ROUTES must be a JSON array of host routes")
	}

	routes := make(DistributionHostRoutes, len(entries))
	for _, entry := range entries {
		key, _, ok := DistributionAuthority(entry.Host)
		if !ok {
			return nil, fmt.Errorf("invalid ARKA_OCI_HOST_ROUTES host %q", entry.Host)
		}
		if _, duplicate := routes[key]; duplicate {
			return nil, fmt.Errorf("duplicate ARKA_OCI_HOST_ROUTES host %q", entry.Host)
		}
		if entry.WriteRepository == "" {
			entry.WriteRepository = entry.ReadRepository
		}
		if !distributionRepoName.MatchString(entry.ReadRepository) || !distributionRepoName.MatchString(entry.WriteRepository) {
			return nil, fmt.Errorf("invalid ARKA_OCI_HOST_ROUTES repository name for host %q", entry.Host)
		}
		routes[key] = entry
	}
	return routes, nil
}
