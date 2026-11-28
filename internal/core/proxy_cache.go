package core

import (
	"context"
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
)

type negCacheEntry struct {
	expiresAt time.Time
}

type proxyFlightResult struct {
	asset domain.Asset
	found bool
	err   error
}

type proxyFlight struct {
	done chan struct{}
	res  proxyFlightResult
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

func (m *proxyCacheManager) doFlight(ctx context.Context, key proxyCacheKey, fn func() (domain.Asset, bool, error)) (domain.Asset, bool, error) {
	m.mu.Lock()
	if existing, ok := m.flights[key]; ok {
		m.mu.Unlock()
		select {
		case <-existing.done:
			return existing.res.asset, existing.res.found, existing.res.err
		case <-ctx.Done():
			return domain.Asset{}, false, ctx.Err()
		}
	}
	fl := &proxyFlight{done: make(chan struct{})}
	m.flights[key] = fl
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		delete(m.flights, key)
		m.mu.Unlock()
		close(fl.done)
	}()

	fl.res.asset, fl.res.found, fl.res.err = fn()
	return fl.res.asset, fl.res.found, fl.res.err
}

// ResolveProxyAsset implements spi.SmartProxyRuntime with:
// 1. Split metadata vs. artifact TTL (Mutable=true uses MetadataCacheTTLSec; Mutable=false uses CacheTTLSeconds)
// 2. Negative caching for upstream 404/410 responses (NegativeCacheTTLSec)
// 3. Singleflight request coalescing to eliminate upstream thundering herds
// 4. Conditional If-None-Match (304 Not Modified) revalidation when UpstreamETag is cached
// 5. Stale-if-error fallback when an upstream temporarily errors out
func (k *Kernel) ResolveProxyAsset(ctx context.Context, repo domain.Repository, relPath string, opts spi.ProxyCacheOptions) (domain.Asset, bool, error) {
	return k.resolveProxyAsset(ctx, repo, relPath, opts, func(ctx context.Context, response *spi.UpstreamResponse) (domain.Asset, error) {
		return spi.StoreProxyResponse(ctx, k, repo, relPath, opts, response)
	})
}

func (k *Kernel) resolveProxyAsset(ctx context.Context, repo domain.Repository, relPath string, opts spi.ProxyCacheOptions, storeResponse func(context.Context, *spi.UpstreamResponse) (domain.Asset, error)) (domain.Asset, bool, error) {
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
	asset, found, err := k.proxyCache.doFlight(ctx, cacheKey, func() (domain.Asset, bool, error) {
		// Double-check cache after acquiring flight leader role.
		if err := k.authorizeProxyPath(ctx, repo, relPath); err != nil {
			return domain.Asset{}, false, err
		}
		if latest, err := k.store.GetAssetByPath(ctx, repo.ID, relPath); err == nil {
			cached = latest
			hasCached = true
			if isAssetFresh(latest, ttl, k.proxyCache.now()) {
				k.metrics.RecordProxyCache(repo.Format, "hit")
				return latest, true, nil
			}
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
			now := k.proxyCache.now()
			cached.CachedAt = &now
			if up.ETag != "" {
				cached.UpstreamETag = up.ETag
			}
			if refreshed, upErr := k.store.UpsertAsset(ctx, cached); upErr == nil {
				cached = refreshed
			}
			k.proxyCache.clearNegativeCache(cacheKey)
			k.metrics.RecordProxyCache(repo.Format, "revalidated")
			return cached, true, nil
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

		stored, err := storeResponse(ctx, up)
		if err != nil {
			return domain.Asset{}, false, err
		}
		k.proxyCache.clearNegativeCache(cacheKey)
		k.metrics.RecordProxyCache(repo.Format, "miss")
		return stored, true, nil
	})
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
