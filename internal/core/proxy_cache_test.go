package core

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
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
		current.UpstreamETag != observed.UpstreamETag || current.CachedAt == nil ||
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
					w.Header().Set("ETag", `"delayed"`)
					w.WriteHeader(http.StatusNotModified)
				case <-r.Context().Done():
				}
			}))
			defer upstream.Close()
			defer cancel()

			repo.Upstream = &domain.UpstreamConfig{URL: upstream.URL, CacheTTLSeconds: 1}
			staleAt := time.Now().Add(-time.Minute)
			old := domain.Asset{ID: domain.NewAssetID(), RepoID: repo.ID, Path: "object", BlobID: domain.NewBlobID(),
				UpstreamETag: `"old"`, CachedAt: &staleAt, SHA256: "old digest"}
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
			flight, _, err := k.joinProxyFlight(requestCtx, key, func(fillCtx context.Context) (domain.Asset, bool, error) {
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
