package core

import (
	"context"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
)

func validateProxyPolicy(kind domain.RepoType, rule *domain.RoutingRuleID, p domain.ProxyPolicy) error {
	if kind != domain.RepoTypeProxy && (rule != nil || p.OutboundBlocked || p.OutboundProxyMode != "" || len(p.AllowedRedirectHosts) > 0 || p.MinimumReleaseAgeMinutes != 0 || p.RemoteIndexPath != "") {
		return domain.InvalidInput("proxy policy requires a proxy repository")
	}
	if p.MinimumReleaseAgeMinutes > 5256000 {
		return domain.InvalidInput("invalid minimum release age")
	}
	if p.RemoteIndexPath != "" && (!auth.ValidResourcePath(p.RemoteIndexPath) || strings.ContainsAny(p.RemoteIndexPath, "?#:%") || strings.HasPrefix(p.RemoteIndexPath, "//")) {
		return domain.InvalidInput("invalid remote index path")
	}
	return ProxyPolicy(p).Validate()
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
	return validateHostPatterns(p.BypassHosts, false)
}
