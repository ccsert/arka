package core

import (
	"context"
	"crypto/x509"
	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"net"
	"regexp"
	"strings"
)

var dnsLabel = regexp.MustCompile("^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$")

func validateHosts(hosts []string) error {
	if len(hosts) > 64 {
		return domain.InvalidInput("at most 64 hosts are allowed")
	}
	for _, entry := range hosts {
		h := strings.TrimSuffix(entry, ".")
		suffix, wild := strings.CutPrefix(h, "*.")
		if net.ParseIP(suffix) != nil && !wild {
			continue
		}
		if len(suffix) > 253 || wild && (!strings.Contains(suffix, ".") || net.ParseIP(suffix) != nil) {
			return domain.InvalidInput("invalid wildcard host")
		}
		for _, label := range strings.Split(suffix, ".") {
			if !dnsLabel.MatchString(label) {
				return domain.InvalidInput("invalid hostname: " + entry)
			}
		}
	}
	return nil
}
func validateProxyPolicy(kind domain.RepoType, rule *domain.RoutingRuleID, p domain.ProxyPolicy) error {
	if kind != domain.RepoTypeProxy && (rule != nil || p.OutboundBlocked || p.OutboundProxyMode != "" || len(p.AllowedRedirectHosts) > 0 || p.MinimumReleaseAgeMinutes != 0 || p.RemoteIndexPath != "" || p.TrustedCAPEM != "") {
		return domain.InvalidInput("proxy policy requires a proxy repository")
	}
	switch p.OutboundProxyMode {
	case "", "inherit", "repo", "direct":
	default:
		return domain.InvalidInput("unknown outbound proxy mode")
	}
	if p.MinimumReleaseAgeMinutes < 0 || p.MinimumReleaseAgeMinutes > 5256000 {
		return domain.InvalidInput("invalid minimum release age")
	}
	if p.RemoteIndexPath != "" && (!auth.ValidResourcePath(p.RemoteIndexPath) || strings.ContainsAny(p.RemoteIndexPath, "?#:") || strings.HasPrefix(p.RemoteIndexPath, "//")) {
		return domain.InvalidInput("invalid remote index path")
	}
	if p.TrustedCAPEM != "" && !x509.NewCertPool().AppendCertsFromPEM([]byte(p.TrustedCAPEM)) {
		return domain.InvalidInput("invalid trusted CA PEM")
	}
	return validateHosts(p.AllowedRedirectHosts)
}

type SystemProxyStore interface {
	GetSystemProxy(context.Context) (domain.SystemProxy, error)
	SystemProxyUsage(context.Context) (int, error)
	PutSystemProxy(context.Context, domain.SystemProxy, *string, func(domain.SystemProxy) error) error
}

func (k *Kernel) SystemProxyStore() (SystemProxyStore, error) {
	s, ok := k.store.(SystemProxyStore)
	if !ok {
		return nil, domain.StorageError("system proxy store unavailable", nil)
	}
	return s, nil
}
func ValidateSystemProxy(p domain.SystemProxy) error {
	if p.URL != "" {
		if _, err := (outboundProxyConfig{p.URL, p.Username, p.Password}).parse(); err != nil {
			return err
		}
	} else if p.Password != "" || p.Username != "" {
		return domain.InvalidInput("proxy URL required with credentials")
	}
	return validateHosts(p.BypassHosts)
}
