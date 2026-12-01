package core

import (
	"context"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/observability"
	"github.com/ccsert/arka/internal/spi"
)

const (
	defaultArtifactCacheTTLSec = 3600 // 1 hour for immutable artifacts
	defaultMetadataCacheTTLSec = 300  // 5 minutes for mutable index/metadata files
	proxyFillBudget            = time.Hour
)

func defaultUpstreamHTTPClient() *http.Client {
	return &http.Client{
		Timeout: proxyFillBudget,
		Transport: &http.Transport{
			DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			ForceAttemptHTTP2:     true,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
			IdleConnTimeout:       60 * time.Second,
			ExpectContinueTimeout: time.Second,
		},
	}
}

type negCacheEntry struct {
	expiresAt time.Time
}

type proxyFlightResult struct {
	asset domain.Asset
	found bool
	err   error
}

type proxyFlight struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	res     proxyFlightResult
}

// A flight inherits shutdown and deadlines from the kernel and keeps the
// initiating request's values for routing, protocol authorization, and tracing.
type proxyFlightContext struct {
	context.Context
	request context.Context
}

func (c proxyFlightContext) Value(key any) any {
	if value := c.Context.Value(key); value != nil {
		return value
	}
	return c.request.Value(key)
}

type proxyCacheKey struct {
	repoID              domain.RepoID
	origin, path, query string
	evidence            bool
}

type proxyCacheManager struct {
	releaseTimes releaseTimeCache
	mu           sync.Mutex
	neg          map[proxyCacheKey]negCacheEntry
	flights      map[proxyCacheKey]*proxyFlight
	now          func() time.Time
}

func newProxyCacheManager() *proxyCacheManager {
	// NewKernel has no error return. Refuse to start with a broken trust configuration.
	if err := ValidateOutboundTLS(); err != nil {
		panic(err)
	}
	return &proxyCacheManager{
		neg:     make(map[proxyCacheKey]negCacheEntry),
		flights: make(map[proxyCacheKey]*proxyFlight),
		now:     func() time.Time { return time.Now().UTC() },
	}
}

func (m *proxyCacheManager) isNegativeCached(key proxyCacheKey) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	ent, ok := m.neg[key]
	if !ok {
		return false
	}
	if !m.now().Before(ent.expiresAt) {
		delete(m.neg, key)
		return false
	}
	return true
}

func (m *proxyCacheManager) setNegativeCache(key proxyCacheKey, ttl time.Duration) {
	if ttl <= 0 {
		return
	}
	now := m.now()
	m.mu.Lock()
	// Opportunistic bound to keep negative cache memory compact under scanning traffic.
	if len(m.neg) >= 4096 {
		for k, v := range m.neg {
			if !now.Before(v.expiresAt) {
				delete(m.neg, k)
			}
		}
	}
	if len(m.neg) >= 4096 {
		for k := range m.neg {
			delete(m.neg, k)
			break
		}
	}
	m.neg[key] = negCacheEntry{expiresAt: now.Add(ttl)}
	m.mu.Unlock()
}

func (m *proxyCacheManager) clearNegativeCache(key proxyCacheKey) {
	m.mu.Lock()
	delete(m.neg, key)
	m.mu.Unlock()
}

func (k *Kernel) joinProxyFlight(ctx context.Context, key proxyCacheKey, fn func(context.Context) (domain.Asset, bool, error)) (*proxyFlight, bool, error) {
	m := k.proxyCache
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if existing, ok := m.flights[key]; ok {
		existing.waiters++
		return existing, false, nil
	}

	// Register under the same lock Shutdown uses to cancel background work.
	k.bgMu.Lock()
	defer k.bgMu.Unlock()
	if err := k.bgCtx.Err(); err != nil {
		return nil, false, err
	}
	fillCtx, cancel := context.WithTimeout(proxyFlightContext{k.bgCtx, context.WithoutCancel(ctx)}, proxyFillBudget)
	fl := &proxyFlight{done: make(chan struct{}), cancel: cancel, waiters: 1}
	m.flights[key] = fl
	k.bgWG.Go(func() {
		defer cancel()
		fl.res.asset, fl.res.found, fl.res.err = fn(fillCtx)
		m.mu.Lock()
		if m.flights[key] == fl {
			delete(m.flights, key)
		}
		close(fl.done)
		m.mu.Unlock()
	})
	return fl, true, nil
}

func (m *proxyCacheManager) leaveFlight(key proxyCacheKey, fl *proxyFlight) {
	m.mu.Lock()
	defer m.mu.Unlock()
	fl.waiters--
	if fl.waiters == 0 && m.flights[key] == fl {
		delete(m.flights, key)
		fl.cancel()
	}
}

// ResolveProxyAsset implements spi.SmartProxyRuntime with:
// 1. Split metadata vs. artifact TTL (Mutable=true uses MetadataCacheTTLSec; Mutable=false uses CacheTTLSeconds)
// 2. Negative caching for upstream 404/410 responses (NegativeCacheTTLSec)
// 3. Singleflight request coalescing to eliminate upstream thundering herds
// 4. Conditional If-None-Match (304 Not Modified) revalidation when UpstreamETag is cached
// 5. Stale-if-error fallback when an upstream temporarily errors out
func (k *Kernel) ResolveProxyAsset(ctx context.Context, repo domain.Repository, relPath string, opts spi.ProxyCacheOptions) (domain.Asset, bool, error) {
	return k.resolveProxyAsset(ctx, repo, relPath, opts, nil)
}

func (k *Kernel) resolveProxyAsset(ctx context.Context, repo domain.Repository, relPath string, opts spi.ProxyCacheOptions, download *proxyDownload) (domain.Asset, bool, error) {
	ctx, end := k.tracer.StartSpan(ctx, "proxy.resolve",
		observability.SpanAttr{Key: "repo.name", Value: repo.Name},
		observability.SpanAttr{Key: "repo.format", Value: repo.Format},
	)
	var spanErr error
	defer func() { end(spanErr) }()

	if err := k.authorizeProtocolRead(ctx, repo, relPath, opts.Coordinate); err != nil {
		return domain.Asset{}, false, err
	}
	if err := k.authorizeProxyPath(ctx, repo, relPath); err != nil {
		return domain.Asset{}, false, err
	}
	cacheKey := proxyCacheKey{repoID: repo.ID, path: relPath}
	if repo.Upstream != nil {
		cacheKey.origin = repo.Upstream.URL
	}
	cacheKey.query, _ = ctx.Value(routingQueryKey{}).(string)
	cacheKey.evidence = ctx.Value(releaseEvidenceKey{}) == true
	ttl := effectiveProxyTTL(repo.Upstream, opts.Mutable)

	cached, headErr := k.store.GetAssetByPath(ctx, repo.ID, relPath)
	hasCached := headErr == nil
	if k.outboundProxies.settings(repo).OutboundBlocked {
		if hasCached {
			k.metrics.RecordProxyCache(repo.Format, "hit")
			return cached, true, nil
		}
		if headErr != nil && !domain.IsCode(headErr, domain.ErrCodeNotFound) {
			return domain.Asset{}, false, headErr
		}
		return domain.Asset{}, false, blockedError()
	}
	if hasCached && isAssetFresh(cached, ttl, k.proxyCache.now()) {
		k.metrics.RecordProxyCache(repo.Format, "hit")
		return cached, true, nil
	}

	evidence := cacheKey.evidence
	negativeEnabled := !evidence && repo.Upstream != nil && repo.Upstream.NegativeCacheTTLSec > 0
	if negativeEnabled && k.proxyCache.isNegativeCached(cacheKey) {
		k.metrics.RecordProxyCache(repo.Format, "negative_hit")
		return domain.Asset{}, false, nil
	}

	// Singleflight coalesce concurrent fetches for the exact same repo + path.
	fl, leader, err := k.joinProxyFlight(ctx, cacheKey, func(ctx context.Context) (domain.Asset, bool, error) {
		// Double-check cache after acquiring flight leader role.
		if err := k.authorizeProxyPath(ctx, repo, relPath); err != nil {
			return domain.Asset{}, false, err
		}
		cached, err := k.store.GetAssetByPath(ctx, repo.ID, relPath)
		if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
			return domain.Asset{}, false, err
		}
		hasCached := err == nil
		if hasCached && isAssetFresh(cached, ttl, k.proxyCache.now()) {
			k.metrics.RecordProxyCache(repo.Format, "hit")
			return cached, true, nil
		}
		if negativeEnabled && k.proxyCache.isNegativeCached(cacheKey) {
			k.metrics.RecordProxyCache(repo.Format, "negative_hit")
			return domain.Asset{}, false, nil
		}

		fetchOpts := spi.UpstreamFetchOptions{Headers: opts.Headers, ResourcePath: relPath}
		// ETags are scoped to one upstream URL. Mirrors with fallback layouts
		// may have cached their bytes from a different URL.
		if hasCached && len(opts.UpstreamPaths) <= 1 {
			fetchOpts.IfNoneMatch = cached.UpstreamETag
		}

		up, err := spi.FetchProxyUpstream(relPath, opts, func(path string) (*spi.UpstreamResponse, error) {
			if opts.Fetch != nil {
				if err := k.authorizeProxyPath(ctx, repo, relPath); err != nil {
					return nil, err
				}
				return opts.Fetch(ctx, repo, path)
			}
			return k.fetchUpstream(ctx, repo, path, fetchOpts)
		})
		if err != nil {
			if hasCached && !evidence {
				k.metrics.RecordProxyCache(repo.Format, "stale")
				return cached, true, nil
			}
			k.metrics.RecordProxyCache(repo.Format, "error")
			return domain.Asset{}, false, err
		}
		defer up.Body.Close()

		if up.StatusCode == http.StatusNotModified && hasCached {
			if err := k.authorizeProxyPath(ctx, repo, relPath); err != nil {
				return domain.Asset{}, false, err
			}
			asset, touched, err := k.store.TouchProxyAssetCache(ctx, cached, k.proxyCache.now(), up.ETag)
			if err != nil {
				return domain.Asset{}, false, err
			}
			if !touched {
				asset, err = k.store.GetAssetByPath(ctx, repo.ID, relPath)
				if domain.IsCode(err, domain.ErrCodeNotFound) {
					return domain.Asset{}, false, nil
				}
				if err != nil {
					return domain.Asset{}, false, err
				}
				k.metrics.RecordProxyCache(repo.Format, "hit")
			} else {
				k.metrics.RecordProxyCache(repo.Format, "revalidated")
			}
			k.proxyCache.clearNegativeCache(cacheKey)
			return asset, true, nil
		}

		if up.StatusCode == http.StatusNotFound || up.StatusCode == http.StatusGone {
			if negativeEnabled {
				k.proxyCache.setNegativeCache(cacheKey, time.Duration(repo.Upstream.NegativeCacheTTLSec)*time.Second)
			}
			k.metrics.RecordProxyCache(repo.Format, "miss_not_found")
			return domain.Asset{}, false, nil
		}

		if up.StatusCode != http.StatusOK {
			if hasCached && (up.StatusCode >= http.StatusInternalServerError || up.StatusCode == http.StatusTooManyRequests) {
				k.metrics.RecordProxyCache(repo.Format, "stale")
				return cached, true, nil
			}
			k.metrics.RecordProxyCache(repo.Format, "error")
			return domain.Asset{}, false, nil
		}

		var stored domain.Asset
		if download != nil && download.canStream {
			stored, err = k.stageProxyResponse(ctx, repo, relPath, opts, up, download)
		} else {
			stored, err = spi.StoreProxyResponse(ctx, k, repo, relPath, opts, up)
		}
		if err != nil {
			return domain.Asset{}, false, err
		}
		k.proxyCache.clearNegativeCache(cacheKey)
		k.metrics.RecordProxyCache(repo.Format, "miss")
		return stored, true, nil
	})
	if err != nil {
		return domain.Asset{}, false, err
	}
	defer k.proxyCache.leaveFlight(cacheKey, fl)
	if leader && download != nil && download.canStream {
		if err := download.serve(ctx, fl.done); err != nil {
			spanErr = err
			return domain.Asset{}, false, err
		}
	}
	select {
	case <-ctx.Done():
		spanErr = ctx.Err()
		return domain.Asset{}, false, spanErr
	case <-fl.done:
	}
	asset, found, err := fl.res.asset, fl.res.found, fl.res.err
	// The leader may be from before a routing policy update, and may have
	// found a stale asset after an upstream failure.
	if found {
		if routeErr := k.authorizeProxyPath(ctx, repo, relPath); routeErr != nil {
			asset, found, err = domain.Asset{}, false, routeErr
		}
	}
	spanErr = err
	return asset, found, err
}

func effectiveProxyTTL(u *domain.UpstreamConfig, mutable bool) time.Duration {
	artSec := defaultArtifactCacheTTLSec
	if u != nil && u.CacheTTLSeconds > 0 {
		artSec = u.CacheTTLSeconds
	}
	if !mutable {
		return time.Duration(artSec) * time.Second
	}
	metaSec := defaultMetadataCacheTTLSec
	if u != nil && u.MetadataCacheTTLSec > 0 {
		metaSec = u.MetadataCacheTTLSec
	} else if artSec < metaSec {
		metaSec = artSec
	}
	return time.Duration(metaSec) * time.Second
}

func isAssetFresh(asset domain.Asset, ttl time.Duration, now time.Time) bool {
	if asset.CachedAt == nil {
		// Promoted or directly imported durable asset has no cache expiry.
		return true
	}
	if ttl <= 0 {
		return false
	}
	return now.Sub(*asset.CachedAt) < ttl
}
