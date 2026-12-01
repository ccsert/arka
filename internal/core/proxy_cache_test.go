package core

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (s *runtimeAssetStore) TouchProxyAssetCache(ctx context.Context, observed domain.Asset, now time.Time, etag string) (domain.Asset, bool, error) {
	if err := ctx.Err(); err != nil {
		return domain.Asset{}, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.assets[observed.Path]
	if !ok || current.ID != observed.ID || current.BlobID != observed.BlobID ||
		current.UpstreamETag != observed.UpstreamETag || current.UpstreamSourceURLHash != observed.UpstreamSourceURLHash || current.CachedAt == nil ||
		observed.CachedAt == nil || !current.CachedAt.Equal(*observed.CachedAt) {
		return domain.Asset{}, false, nil
	}
	if now.After(*current.CachedAt) {
		current.CachedAt = &now
	}
	if etag != "" {
		current.UpstreamETag = etag
	}
	s.assets[current.Path] = current
	return current, true, nil
}

func TestProxyRevalidationReadsCurrentAssetAfterConditionalUpdateMiss(t *testing.T) {
	for _, name := range []string{"replacement", "cleaned"} {
		t.Run(name, func(t *testing.T) {
			k, store, blob, repo := newV02Runtime()
			peer := NewKernel(KernelOptions{Store: store, DefaultPoolID: repo.PoolID, DefaultBlobStore: blob})
			revalidate := make(chan string, 1)
			resume := make(chan struct{})
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("X-Test-Replica") == "peer" {
					w.Header().Set("ETag", `"new"`)
					_, _ = io.WriteString(w, "replacement bytes")
					return
				}
				revalidate <- r.Header.Get("If-None-Match")
				select {
				case <-resume:
					w.Header().Set("ETag", `"old"`)
					w.WriteHeader(http.StatusNotModified)
				case <-r.Context().Done():
				}
			}))
			defer upstream.Close()
			defer cancel()

			repo.Upstream = &domain.UpstreamConfig{URL: upstream.URL, CacheTTLSeconds: 1}
			staleAt := time.Now().Add(-time.Minute)
			old := domain.Asset{ID: domain.NewAssetID(), RepoID: repo.ID, Path: "object", BlobID: domain.NewBlobID(),
				UpstreamETag: `"old"`, UpstreamSourceURLHash: proxySourceURLHash(upstream.URL + "/object"), CachedAt: &staleAt, SHA256: "old digest"}
			store.assets[old.Path] = old
			result := make(chan proxyFlightResult, 1)
			go func() {
				asset, found, err := k.ResolveProxyAsset(ctx, repo, old.Path, spi.ProxyCacheOptions{})
				result <- proxyFlightResult{asset, found, err}
			}()
			if got := awaitProxyTest(t, ctx, revalidate); got != old.UpstreamETag {
				t.Fatalf("If-None-Match = %q, want %q", got, old.UpstreamETag)
			}

			var replacement domain.Asset
			if name == "cleaned" {
				store.mu.Lock()
				delete(store.assets, old.Path)
				store.mu.Unlock()
			} else {
				asset, found, err := peer.ResolveProxyAsset(ctx, repo, old.Path, spi.ProxyCacheOptions{
					Headers: http.Header{"X-Test-Replica": {"peer"}},
				})
				if err != nil || !found || asset.BlobID == old.BlobID || asset.UpstreamETag != `"new"` {
					t.Fatalf("peer replacement = %+v, found = %v, err = %v", asset, found, err)
				}
				replacement = asset
			}
			close(resume)
			got := awaitProxyTest(t, ctx, result)
			saved, err := store.GetAssetByPath(ctx, repo.ID, old.Path)
			if name == "cleaned" {
				if got.err != nil || got.found || !domain.IsCode(err, domain.ErrCodeNotFound) {
					t.Fatalf("deleted asset reappeared: result = %+v, saved = %+v, err = %v", got, saved, err)
				}
			} else if got.err != nil || !got.found || got.asset != replacement || err != nil || saved != replacement {
				t.Fatalf("delayed 304 changed replacement: result = %+v, saved = %+v, err = %v", got, saved, err)
			}
		})
	}
}

func TestProxyFlightUsesKernelLifetimeAndCancelsWhenUnused(t *testing.T) {
	for _, reason := range []string{"no waiters", "shutdown"} {
		t.Run(reason, func(t *testing.T) {
			k, _, _, _ := newV02Runtime()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			requestCtx, stopRequest := context.WithCancel(ctx)
			defer stopRequest()
			key := proxyCacheKey{path: "object"}
			started := make(chan time.Time, 1)
			flight, _, err := k.joinProxyFlight(requestCtx, key, func(fillCtx context.Context, _ *proxyFlight) (domain.Asset, bool, error) {
				deadline, _ := fillCtx.Deadline()
				started <- deadline
				<-fillCtx.Done()
				return domain.Asset{}, false, fillCtx.Err()
			})
			if err != nil {
				t.Fatal(err)
			}
			if remaining := time.Until(awaitProxyTest(t, ctx, started)); remaining < proxyFillBudget-time.Minute || remaining > proxyFillBudget {
				t.Fatalf("fill budget = %v", remaining)
			}
			if reason == "shutdown" {
				if err := k.Shutdown(ctx); err != nil {
					t.Fatal(err)
				}
			}
			k.proxyCache.leaveFlight(key, flight)
			awaitProxyTest(t, ctx, flight.done)
			if flight.res.err != context.Canceled {
				t.Fatalf("fill error = %v", flight.res.err)
			}
		})
	}
}

func awaitProxyTest[T any](t *testing.T, ctx context.Context, ch <-chan T) T {
	t.Helper()
	select {
	case result := <-ch:
		return result
	case <-ctx.Done():
		t.Fatalf("proxy test timed out: %v", ctx.Err())
		var zero T
		return zero
	}
}

func TestProxyRevalidationRequiresMatchingSentValidator(t *testing.T) {
	const path, oldTag = "object", `"old"`
	tests := []struct {
		name, cachedETag, responseETag, sentETag string
		paths                                    []string
		redirect                                 bool
		unknownSource                            bool
	}{
		{name: "empty stored ETag", responseETag: oldTag},
		{name: "legacy entry with unknown source", cachedETag: oldTag, responseETag: oldTag, unknownSource: true},
		{name: "multiple layouts disable the validator", cachedETag: oldTag, responseETag: oldTag, paths: []string{"layout-a", "layout-b"}},
		{name: "different response validator", cachedETag: oldTag, responseETag: `"other"`, sentETag: oldTag},
		{name: "empty response ETag header", cachedETag: oldTag, sentETag: oldTag},
		{name: "different redirect resource", cachedETag: oldTag, responseETag: oldTag, redirect: true},
		{name: "wildcard is not a cached validator", cachedETag: "*", responseETag: oldTag},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			k, store, _, repo := newV02Runtime()
			headers := make(chan string, 2)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.redirect && r.URL.Path == "/"+path {
					http.Redirect(w, r, "/different", http.StatusTemporaryRedirect)
					return
				}
				headers <- r.Header.Get("If-None-Match")
				w.Header().Set("ETag", tc.responseETag)
				w.WriteHeader(http.StatusNotModified)
			}))
			defer upstream.Close()
			repo.Upstream = &domain.UpstreamConfig{URL: upstream.URL, CacheTTLSeconds: 1}
			staleAt := time.Now().Add(-time.Hour)
			old := domain.Asset{ID: domain.NewAssetID(), RepoID: repo.ID, BlobID: domain.NewBlobID(),
				Path: path, CachedAt: &staleAt, UpstreamETag: tc.cachedETag, UpstreamSourceURLHash: proxySourceURLHash(upstream.URL + "/" + path)}
			if tc.unknownSource {
				old.UpstreamSourceURLHash = ""
			}
			store.assets[path] = old
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			_, found, err := k.ResolveProxyAsset(ctx, repo, path, spi.ProxyCacheOptions{UpstreamPaths: tc.paths})
			if found || !domain.IsCode(err, domain.ErrCodeUpstreamError) {
				t.Fatalf("unexpected 304 resolved the asset: found=%v, err=%v", found, err)
			}
			if sent := awaitProxyTest(t, ctx, headers); sent != tc.sentETag {
				t.Fatalf("If-None-Match = %q, want %q", sent, tc.sentETag)
			}
			saved, err := store.GetAssetByPath(ctx, repo.ID, path)
			if err != nil || saved != old {
				t.Fatalf("unexpected 304 changed the stale asset: %+v, %v", saved, err)
			}
		})
	}
}

func TestAbandonedProxyFlightCannotRestoreNegativeCacheAfterReplacement(t *testing.T) {
	const path = "object"
	k, _, _, repo := newV02Runtime()
	repo.Upstream = &domain.UpstreamConfig{URL: "https://unused.test", NegativeCacheTTLSec: 30}
	key := proxyCacheKey{repoID: repo.ID, origin: repo.Upstream.URL, path: path}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	leaderCtx, stopLeader := context.WithCancel(ctx)
	defer stopLeader()

	oldStarted, resumeOld := make(chan struct{}), make(chan struct{})
	releaseOld := sync.OnceFunc(func() { close(resumeOld) })
	defer releaseOld()
	oldResult := make(chan error, 1)
	go func() {
		_, _, err := k.ResolveProxyAsset(leaderCtx, repo, path, spi.ProxyCacheOptions{
			Fetch: func(context.Context, domain.Repository, string) (*spi.UpstreamResponse, error) {
				close(oldStarted)
				<-resumeOld
				return &spi.UpstreamResponse{StatusCode: http.StatusNotFound, Body: http.NoBody}, nil
			},
		})
		oldResult <- err
	}()
	awaitProxyTest(t, ctx, oldStarted)
	k.proxyCache.mu.Lock()
	oldFlight := k.proxyCache.flights[key]
	k.proxyCache.mu.Unlock()
	stopLeader()
	if err := awaitProxyTest(t, ctx, oldResult); !errors.Is(err, context.Canceled) {
		t.Fatalf("first request did not cancel: %v", err)
	}
	const content = "new response"
	_, found, err := k.ResolveProxyAsset(ctx, repo, path, spi.ProxyCacheOptions{
		Fetch: func(context.Context, domain.Repository, string) (*spi.UpstreamResponse, error) {
			return &spi.UpstreamResponse{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(content)), ContentLength: int64(len(content))}, nil
		},
	})
	if !found || err != nil {
		t.Fatalf("replacement did not cache its 200: found=%v, err=%v", found, err)
	}
	releaseOld()
	awaitProxyTest(t, ctx, oldFlight.done)
	if k.proxyCache.isNegativeCached(key) {
		t.Fatal("abandoned flight wrote a negative cache entry after its replacement succeeded")
	}
}

func TestProxyRevalidationAcceptsHTTP2NotModifiedWithoutResponseETag(t *testing.T) {
	const path, etag = "object", `W/"version"`
	k, store, _, repo := newV02Runtime()
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 2 || r.Header.Get("If-None-Match") != etag {
			t.Errorf("upstream got %s with If-None-Match %q", r.Proto, r.Header.Get("If-None-Match"))
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNotModified)
	}))
	upstream.EnableHTTP2 = true
	upstream.StartTLS()
	defer upstream.Close()
	k.httpClient = upstream.Client()
	repo.Upstream = &domain.UpstreamConfig{URL: upstream.URL, CacheTTLSeconds: 1}
	staleAt := time.Now().Add(-time.Hour)
	store.assets[path] = domain.Asset{ID: domain.NewAssetID(), RepoID: repo.ID, BlobID: domain.NewBlobID(),
		Path: path, CachedAt: &staleAt, UpstreamETag: etag, UpstreamSourceURLHash: proxySourceURLHash(upstream.URL + "/" + path)}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	asset, found, err := k.ResolveProxyAsset(ctx, repo, path, spi.ProxyCacheOptions{})
	if err != nil || !found || asset.CachedAt == nil || !asset.CachedAt.After(staleAt) || asset.UpstreamETag != etag {
		t.Fatalf("valid HTTP/2 304 did not refresh the cache: %+v, found=%v, err=%v", asset, found, err)
	}
}

func TestProxyRevalidationRejects304FromDifferentCachedSource(t *testing.T) {
	const path, etag = "object", `"v1"`
	k, store, _, repo := newV02Runtime()
	now := time.Now()
	k.proxyCache.now = func() time.Time { return now }
	var mode atomic.Int32
	sent := make(chan string, 8)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent <- r.URL.Path + " " + r.Header.Get("If-None-Match")
		switch mode.Load() {
		case 0:
			if r.URL.Path == "/object" {
				http.Redirect(w, r, "/mirror/object", http.StatusTemporaryRedirect)
				return
			}
			w.Header().Set("ETag", etag)
			_, _ = io.WriteString(w, "mirror bytes")
		case 1:
			w.Header().Set("ETag", etag)
			w.WriteHeader(http.StatusNotModified)
		case 2:
			w.Header().Set("ETag", etag)
			_, _ = io.WriteString(w, "direct origin bytes")
		}
	}))
	defer upstream.Close()
	repo.Upstream = &domain.UpstreamConfig{URL: upstream.URL, CacheTTLSeconds: 1}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	old, found, err := k.ResolveProxyAsset(ctx, repo, path, spi.ProxyCacheOptions{})
	if !found || err != nil || old.UpstreamETag != etag || old.UpstreamSourceURLHash != proxySourceURLHash(upstream.URL+"/mirror/object") {
		t.Fatalf("cache did not record the final source: %+v, found=%v, %v", old, found, err)
	}
	for _, want := range []string{"/object ", "/mirror/object "} {
		if request := awaitProxyTest(t, ctx, sent); request != want {
			t.Fatalf("sent %q, want %q", request, want)
		}
	}

	mode.Store(1)
	now = now.Add(time.Minute)
	opts := spi.ProxyCacheOptions{Headers: http.Header{"if-none-match": {etag}}}
	_, found, err = k.ResolveProxyAsset(ctx, repo, path, opts)
	if found || !domain.IsCode(err, domain.ErrCodeUpstreamError) {
		t.Fatalf("unconditional 304 resolved old mirror bytes: found=%v, err=%v", found, err)
	}
	if request := awaitProxyTest(t, ctx, sent); request != "/object " {
		t.Fatalf("validator leaked to the different source: %q", request)
	}
	saved, err := store.GetAssetByPath(ctx, repo.ID, path)
	if err != nil || saved != old {
		t.Fatalf("unconditional 304 touched the old cache: %+v, %v", saved, err)
	}

	mode.Store(2)
	current, found, err := k.ResolveProxyAsset(ctx, repo, path, spi.ProxyCacheOptions{})
	if !found || err != nil || current.SHA256 == old.SHA256 || current.UpstreamSourceURLHash != proxySourceURLHash(upstream.URL+"/object") {
		t.Fatalf("200 did not replace the old source and bytes: %+v, found=%v, %v", current, found, err)
	}
	if request := awaitProxyTest(t, ctx, sent); request != "/object " {
		t.Fatalf("replacement GET was conditional: %q", request)
	}
}
