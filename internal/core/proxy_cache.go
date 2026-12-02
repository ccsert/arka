package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/observability"
	"github.com/ccsert/arka/internal/spi"
)

const (
	defaultArtifactCacheTTLSec  = 3600 // 1 hour for immutable artifacts
	defaultMetadataCacheTTLSec  = 300  // 5 minutes for mutable index/metadata files
	proxyFillBudget             = time.Hour
	defaultProxyReadIdleTimeout = 2 * time.Minute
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
	releaseTimes    releaseTimeCache
	mu              sync.Mutex
	neg             map[proxyCacheKey]negCacheEntry
	flights         map[proxyCacheKey]*proxyFlight
	now             func() time.Time
	readIdleTimeout time.Duration
}

func newProxyCacheManager() *proxyCacheManager {
	// NewKernel has no error return. Refuse to start with a broken trust configuration.
	if err := ValidateOutboundTLS(); err != nil {
		panic(err)
	}
	return &proxyCacheManager{
		neg:             make(map[proxyCacheKey]negCacheEntry),
		flights:         make(map[proxyCacheKey]*proxyFlight),
		now:             func() time.Time { return time.Now().UTC() },
		readIdleTimeout: defaultProxyReadIdleTimeout,
	}
}

func (m *proxyCacheManager) isNegativeCached(key proxyCacheKey) bool {
	return !m.negativeCacheExpiry(key).IsZero()
}

func (m *proxyCacheManager) negativeCacheExpiry(key proxyCacheKey) time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	ent, ok := m.neg[key]
	if !ok {
		return time.Time{}
	}
	if !m.now().Before(ent.expiresAt) {
		delete(m.neg, key)
		return time.Time{}
	}
	return ent.expiresAt
}

func proxyCacheKeyFor(ctx context.Context, repo domain.Repository, path string) proxyCacheKey {
	key := proxyCacheKey{repoID: repo.ID, path: path}
	if repo.Upstream != nil {
		key.origin = repo.Upstream.URL
	}
	key.query, _ = ctx.Value(routingQueryKey{}).(string)
	key.evidence = ctx.Value(releaseEvidenceKey{}) == true
	return key
}

func (m *proxyCacheManager) setNegativeCache(key proxyCacheKey, flight *proxyFlight, ttl time.Duration) {
	if ttl <= 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.flights[key] != flight {
		return
	}
	now := m.now()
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
}

func (m *proxyCacheManager) clearNegativeCache(key proxyCacheKey, flight *proxyFlight) {
	m.mu.Lock()
	if m.flights[key] == flight {
		delete(m.neg, key)
	}
	m.mu.Unlock()
}

func (k *Kernel) joinProxyFlight(ctx context.Context, key proxyCacheKey, fn func(context.Context, *proxyFlight) (domain.Asset, bool, error)) (*proxyFlight, bool, error) {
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
		fl.res.asset, fl.res.found, fl.res.err = fn(fillCtx, fl)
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
	cacheKey := proxyCacheKeyFor(ctx, repo, relPath)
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
	fl, leader, err := k.joinProxyFlight(ctx, cacheKey, func(ctx context.Context, flight *proxyFlight) (domain.Asset, bool, error) {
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

		fetchOpts := spi.UpstreamFetchOptions{Headers: proxyFetchHeaders(opts.Headers), ResourcePath: relPath}
		var validator proxyValidator
		up, err := spi.FetchProxyUpstream(relPath, opts, func(path string) (*spi.UpstreamResponse, error) {
			if opts.Fetch != nil {
				if err := k.authorizeProxyPath(ctx, repo, relPath); err != nil {
					return nil, err
				}
				return opts.Fetch(ctx, repo, path)
			}
			requestCtx := ctx
			// Fallback layouts and legacy cache entries may have a different source.
			if hasCached && repo.Upstream != nil && len(opts.UpstreamPaths) <= 1 && validProxyETag(cached.UpstreamETag) {
				target, parseErr := url.Parse(proxyUpstreamURL(repo.Upstream.URL, path))
				if parseErr == nil && cached.UpstreamSourceURLHash == proxySourceURLHash(target.String()) {
					fetchOpts.IfNoneMatch = cached.UpstreamETag
					requestCtx = validator.trace(ctx, target.String(), cached.UpstreamETag)
				}
			}
			return k.fetchUpstream(requestCtx, repo, path, fetchOpts)
		})
		if err != nil {
			// A format's explicit payload limit is a rejection, not an
			// upstream outage for which stale data is allowed.
			failure, typed := domain.AsError(err)
			if hasCached && !evidence && (!typed || failure.Status != http.StatusRequestEntityTooLarge) {
				k.metrics.RecordProxyCache(repo.Format, "stale")
				return cached, true, nil
			}
			k.metrics.RecordProxyCache(repo.Format, "error")
			return domain.Asset{}, false, err
		}
		defer func() { _ = up.Body.Close() }()

		if up.StatusCode == http.StatusNotModified {
			if !validator.validates(up) {
				k.metrics.RecordProxyCache(repo.Format, "error")
				return domain.Asset{}, false, domain.UpstreamError("upstream 304 did not validate the cached representation", nil)
			}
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
			k.proxyCache.clearNegativeCache(cacheKey, flight)
			return asset, true, nil
		}

		if up.StatusCode == http.StatusNotFound || up.StatusCode == http.StatusGone {
			if negativeEnabled {
				k.proxyCache.setNegativeCache(cacheKey, flight, time.Duration(repo.Upstream.NegativeCacheTTLSec)*time.Second)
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

		storeCtx := context.WithValue(ctx, proxySourceURLHashKey{}, proxySourceURLHash(up.URL))
		var stored domain.Asset
		if download != nil && download.canStream {
			stored, err = k.stageProxyResponse(storeCtx, repo, relPath, opts, up, download)
		} else {
			stored, err = spi.StoreProxyResponse(storeCtx, k, repo, relPath, opts, up)
		}
		if err != nil {
			return domain.Asset{}, false, err
		}
		k.proxyCache.clearNegativeCache(cacheKey, flight)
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

type proxySourceURLHashKey struct{}
type proxyValidatorKey struct{}

func proxyUpstreamURL(origin, path string) string {
	return strings.TrimRight(origin, "/") + "/" + strings.TrimLeft(path, "/")
}

func proxySourceURLHash(source string) string {
	if source == "" {
		return ""
	}
	digest := sha256.Sum256([]byte(source))
	return hex.EncodeToString(digest[:])
}

func proxyFetchHeaders(headers http.Header) http.Header {
	clean := headers.Clone()
	for key := range clean {
		if strings.EqualFold(key, "If-None-Match") || strings.EqualFold(key, "If-Modified-Since") {
			delete(clean, key)
		}
	}
	return clean
}

// proxyValidator tracks the header actually written by the transport. A
// redirected URL has its own validators, even if the origin is unchanged.
type proxyValidator struct {
	mu           sync.Mutex
	url, etag    string
	headerFields int
	sentETag     string
	matched      bool
}

func (v *proxyValidator) trace(ctx context.Context, target, etag string) context.Context {
	v.url, v.etag = target, etag
	ctx = context.WithValue(ctx, proxyValidatorKey{}, v)
	return httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		WroteHeaderField: func(key string, values []string) {
			if !strings.EqualFold(key, "If-None-Match") {
				return
			}
			v.mu.Lock()
			defer v.mu.Unlock()
			v.headerFields++
			if len(values) == 1 {
				v.sentETag = values[0]
			}
		},
		WroteHeaders: func() {
			v.mu.Lock()
			defer v.mu.Unlock()
			v.matched = v.headerFields == 1 && v.sentETag == etag
			v.headerFields, v.sentETag = 0, ""
		},
	})
}

func (v *proxyValidator) validates(up *spi.UpstreamResponse) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	tags := up.Header.Values("ETag")
	return v.matched && up.URL == v.url &&
		(len(tags) == 0 || len(tags) == 1 && tags[0] == v.etag)
}

func validProxyETag(etag string) bool {
	opaque := strings.TrimPrefix(etag, "W/")
	if len(opaque) < 2 || opaque[0] != '"' || opaque[len(opaque)-1] != '"' {
		return false
	}
	for i := 1; i < len(opaque)-1; i++ {
		if b := opaque[i]; b < 0x21 || b == '"' || b == 0x7f {
			return false
		}
	}
	return true
}

var errProxyReadIdle = errors.New("upstream proxy response body read timed out without progress")

// Each client.Do gets its own transport wrapper so an idle hop can stop
// redirects without affecting another request on the shared transport.
type proxyIdleTransport struct {
	base    http.RoundTripper
	timeout time.Duration
	stalled atomic.Bool
}

func (t *proxyIdleTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// http.Client ignores errors while draining an intermediate response.
	if t.stalled.Load() {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, errProxyReadIdle
	}
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	ctx, cancel := context.WithCancel(req.Context())
	resp, err := base.RoundTrip(req.WithContext(ctx))
	if err != nil || resp == nil || resp.Body == nil {
		cancel()
		return resp, err
	}
	resp.Body = &proxyIdleBody{
		ReadCloser: resp.Body, timeout: t.timeout, cancel: cancel,
		expired: make(chan struct{}), stalled: &t.stalled,
	}
	return resp, nil
}

// A watchdog runs only while reading the upstream, so storage and client
// backpressure are outside the idle-read budget.
type proxyIdleBody struct {
	io.ReadCloser
	timeout time.Duration
	cancel  context.CancelFunc
	timer   *time.Timer
	expired chan struct{}
	stalled *atomic.Bool
}

func (b *proxyIdleBody) Close() error {
	defer b.cancel()
	return b.ReadCloser.Close()
}

func (b *proxyIdleBody) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	select {
	case <-b.expired:
		return 0, errProxyReadIdle
	default:
	}
	if b.timer == nil {
		b.timer = time.AfterFunc(b.timeout, func() {
			b.stalled.Store(true)
			b.cancel()
			close(b.expired)
		})
	} else {
		b.timer.Reset(b.timeout)
	}
	for {
		n, err := b.ReadCloser.Read(p)
		if n == 0 && err == nil {
			continue
		}
		if !b.timer.Stop() {
			<-b.expired
			return n, errProxyReadIdle
		}
		return n, err
	}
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
