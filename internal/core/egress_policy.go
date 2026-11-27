package core

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

// ProxyPolicyProvider projects the persisted repository snapshot onto the data plane.
// Install providers before the kernel starts serving.
type ProxyPolicyProvider func(domain.Repository) ProxyPolicy

type ProxyPolicy domain.ProxyPolicy

type SystemProxy struct {
	URL, Username, Password string
	Bypass                  []string
}
type SystemProxyProvider interface {
	SystemOutboundProxy(context.Context) (SystemProxy, error)
}

func (k *Kernel) ConfigureEgress(policy ProxyPolicyProvider, system SystemProxyProvider) {
	k.outboundProxies.policy = policy
	k.outboundProxies.system = system
}

// ConfigureStoredEgress wires the data plane to the same settings as the management API.
func (k *Kernel) ConfigureStoredEgress(store SystemProxyStore) {
	k.ConfigureEgress(func(repo domain.Repository) ProxyPolicy {
		return ProxyPolicy(repo.ProxyPolicy)
	}, storedSystemProxy{store})
}

type storedSystemProxy struct{ store SystemProxyStore }

func (s storedSystemProxy) SystemOutboundProxy(ctx context.Context) (SystemProxy, error) {
	cfg, err := s.store.GetSystemProxy(ctx)
	return SystemProxy{URL: cfg.URL, Username: cfg.Username, Password: cfg.Password, Bypass: cfg.BypassHosts}, err
}

func (p *outboundProxyPool) settings(repo domain.Repository) ProxyPolicy {
	if p.policy == nil {
		return ProxyPolicy{}
	}
	return p.policy(repo)
}

func (k *Kernel) RepositoryProxyPolicy(repo domain.Repository) ProxyPolicy {
	if repo.Type != domain.RepoTypeProxy {
		return ProxyPolicy{}
	}
	return k.outboundProxies.settings(repo)
}

func (policy ProxyPolicy) Validate() error {
	switch policy.OutboundProxyMode {
	case "", "inherit", "direct", "repo":
	default:
		return domain.InvalidInput("unknown outbound proxy mode")
	}
	if policy.MinimumReleaseAgeMinutes < 0 || int64(policy.MinimumReleaseAgeMinutes) > int64((1<<63-1)/time.Minute) {
		return domain.InvalidInput("invalid minimum release age")
	}
	return validateHostPatterns(policy.AllowedRedirectHosts, true)
}

func blockedError() error {
	return &domain.Error{Code: domain.ErrCodeUpstreamError, Status: http.StatusServiceUnavailable, Message: "repository outbound access is blocked and no cached asset is available"}
}

func (p *outboundProxyPool) route(ctx context.Context, u *domain.UpstreamConfig, policy ProxyPolicy, host string) (outboundProxyConfig, error) {
	switch policy.OutboundProxyMode {
	case "direct":
		return outboundProxyConfig{}, nil
	case "inherit":
		if p.system == nil {
			return outboundProxyConfig{}, nil
		}
		cfg, err := p.system.SystemOutboundProxy(ctx)
		if err != nil {
			return outboundProxyConfig{}, err
		}
		if err := validateHostPatterns(cfg.Bypass, false); err != nil {
			return outboundProxyConfig{}, err
		}
		if matchesHost(cfg.Bypass, host, false) {
			return outboundProxyConfig{}, nil
		}
		return outboundProxyConfig{cfg.URL, cfg.Username, cfg.Password}, nil
	case "repo":
		if u.ProxyURL == "" {
			return outboundProxyConfig{}, domain.InvalidInput("repository outbound proxy URL is missing")
		}
	}
	return outboundProxyConfig{u.ProxyURL, u.ProxyUsername, u.ProxyPassword}, nil
}

type outboundHop struct{}
type egressTransport struct {
	pool            *outboundProxyPool
	base            *http.Client
	origin          *url.URL
	upstream        *domain.UpstreamConfig
	policy          ProxyPolicy
	publicReference bool
}

func (t *egressTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	cross := !sameOrigin(t.origin, req.URL)
	if t.publicReference && req.Response == nil {
		read := req.Method == http.MethodGet || req.Method == http.MethodHead
		if !read || len(t.policy.AllowedRedirectHosts) > 0 && !matchesHost(t.policy.AllowedRedirectHosts, req.URL.Hostname(), read) {
			return nil, rejectOutbound(req.URL, "upstream reference is outside permitted public content hosts")
		}
	}
	public := cross || t.publicReference || req.Context().Value(outboundHop{}) == true
	cfg, err := t.pool.route(req.Context(), t.upstream, t.policy, req.URL.Hostname())
	if err != nil {
		return nil, err
	}
	transport, err := t.pool.transport(t.base, cfg, public)
	if err != nil {
		return nil, err
	}
	if public {
		req = req.Clone(req.Context())
		// Only forward content negotiation and cache/range validators across origins.
		headers := make(http.Header)
		for _, key := range []string{"Accept", "Accept-Encoding", "Range", "If-Range", "If-None-Match", "If-Modified-Since", "User-Agent"} {
			for _, v := range req.Header.Values(key) {
				headers.Add(key, v)
			}
		}
		req.Header = headers
		req.Host = ""
	}
	return transport.RoundTrip(req)
}
