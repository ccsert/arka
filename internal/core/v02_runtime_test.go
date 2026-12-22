package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type runtimeAssetStore struct {
	spi.Store
	mu        sync.Mutex
	assets    map[string]domain.Asset
	audit     []domain.AuditEvent
	downloads int
}

func (s *runtimeAssetStore) UpsertBlob(_ context.Context, blob domain.Blob) (domain.Blob, error) {
	return blob, nil
}

func (s *runtimeAssetStore) UpsertAsset(_ context.Context, asset domain.Asset) (domain.Asset, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.assets[asset.Path] = asset
	return asset, nil
}

func (s *runtimeAssetStore) GetAssetByPath(_ context.Context, _ domain.RepoID, path string) (domain.Asset, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if asset, ok := s.assets[path]; ok {
		return asset, nil
	}
	return domain.Asset{}, domain.NotFound("asset not found")
}

func (s *runtimeAssetStore) InsertAuditEvent(_ context.Context, event domain.AuditEvent) error {
	s.audit = append(s.audit, event)
	return nil
}

func (s *runtimeAssetStore) RecordAssetDownload(context.Context, domain.AssetID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.downloads++
	return nil
}

type runtimeBlobStore struct {
	spi.BlobStore
	openCalls, rangeCalls, presignCalls int
	rangeStart, rangeEnd                int64
	presignTTL                          time.Duration
}

func (*runtimeBlobStore) Driver() string { return "test" }

func (*runtimeBlobStore) Put(_ context.Context, reader io.Reader) (spi.BlobDigest, error) {
	payload, err := io.ReadAll(reader)
	return spi.BlobDigest{SHA256: fmt.Sprintf("%x", sha256.Sum256(payload)), SizeBytes: int64(len(payload))}, err
}

func (*runtimeBlobStore) Exists(context.Context, string) (bool, error) { return true, nil }

func (s *runtimeBlobStore) Open(context.Context, string) (io.ReadCloser, error) {
	s.openCalls++
	return io.NopCloser(strings.NewReader("abcdef")), nil
}

func (s *runtimeBlobStore) OpenRange(_ context.Context, _ string, start, end int64) (io.ReadCloser, error) {
	s.rangeCalls++
	s.rangeStart, s.rangeEnd = start, end
	return io.NopCloser(strings.NewReader("abcdef"[start : end+1])), nil
}

func (s *runtimeBlobStore) PresignGet(_ context.Context, _ string, ttl time.Duration) (string, error) {
	s.presignCalls++
	s.presignTTL = ttl
	return "https://storage.example.test/signed", nil
}

type runtimeEventBus struct{ handler spi.EventHandler }

func (b *runtimeEventBus) Subscribe(handler spi.EventHandler)           { b.handler = handler }
func (b *runtimeEventBus) Publish(ctx context.Context, event spi.Event) { b.handler(ctx, event) }

func newV02Runtime() (*Kernel, *runtimeAssetStore, *runtimeBlobStore, domain.Repository) {
	repo := domain.Repository{ID: domain.NewRepoID(), PoolID: domain.NewPoolID(), Name: "packages", Format: "test", Type: domain.RepoTypeProxy}
	store := &runtimeAssetStore{assets: make(map[string]domain.Asset)}
	blob := &runtimeBlobStore{}
	k := NewKernel(KernelOptions{
		Store: store, Events: &runtimeEventBus{}, DefaultPoolID: repo.PoolID, DefaultBlobStore: blob,
		Presign: PresignConfig{Enabled: true, TTL: 2 * time.Minute, MinBytes: 6},
	})
	return k, store, blob, repo
}

func TestKernelServeAssetV02(t *testing.T) {
	k, store, blob, repo := newV02Runtime()
	asset := domain.Asset{ID: domain.NewAssetID(), Path: "object", SizeBytes: 6, SHA256: "observed", ContentType: "application/example"}
	store.assets[asset.Path] = asset
	tests := []struct {
		name, method, byteRange, ifNoneMatch, delivery string
		minBytes                                       int64
		allowPresign                                   bool
		status                                         int
		body, headerRange                              string
		openCalls, rangeCalls, presignCalls            int
	}{
		{name: "head avoids storage", method: http.MethodHead, status: 200},
		{name: "conditional avoids storage", ifNoneMatch: `W/"observed"`, allowPresign: true, status: 304},
		{name: "storage range", byteRange: "bytes=1-3", allowPresign: true, status: 206, body: "bcd", headerRange: "bytes 1-3/6", rangeCalls: 1},
		{name: "invalid range before redirect", byteRange: "bytes=6-", allowPresign: true, status: 416, headerRange: "bytes */6"},
		{name: "below minimum streams", minBytes: 7, allowPresign: true, status: 200, body: "abcdef", openCalls: 1},
		{name: "opt out streams", status: 200, body: "abcdef", openCalls: 1},
		{name: "console streams", delivery: "stream", allowPresign: true, status: 200, body: "abcdef", openCalls: 1},
		{name: "console range", delivery: "stream", allowPresign: true, byteRange: "bytes=1-3", status: 206, body: "bcd", headerRange: "bytes 1-3/6", rangeCalls: 1},
		{name: "redirect at minimum", minBytes: 6, allowPresign: true, status: 302, presignCalls: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			k.presign.MinBytes = tt.minBytes
			blob.openCalls, blob.rangeCalls, blob.presignCalls = 0, 0, 0
			req := httptest.NewRequest(tt.method, "/object", nil)
			store.downloads = 0
			req.Header.Set("Range", tt.byteRange)
			req.Header.Set("X-Arka-Download", tt.delivery)
			req.Header.Set("If-None-Match", tt.ifNoneMatch)
			ctx := auth.WithRequestID(auth.WithPrincipal(req.Context(), domain.Principal{Username: "reader"}), "download-request")
			rec := httptest.NewRecorder()
			err := k.ServeAsset(rec, req.WithContext(ctx), repo, asset.Path, spi.ServeAssetOptions{AllowPresignRedirect: tt.allowPresign})
			if err != nil || rec.Code != tt.status || rec.Body.String() != tt.body || rec.Header().Get("Content-Range") != tt.headerRange {
				t.Fatalf("status = %d, body = %q, headers = %v, err = %v", rec.Code, rec.Body.String(), rec.Header(), err)
			}
			if want := tt.openCalls + tt.rangeCalls + tt.presignCalls; store.downloads != want {
				t.Fatalf("downloads = %d, want %d", store.downloads, want)
			}
			if blob.openCalls != tt.openCalls || blob.rangeCalls != tt.rangeCalls || blob.presignCalls != tt.presignCalls {
				t.Fatalf("storage calls: open=%d range=%d presign=%d", blob.openCalls, blob.rangeCalls, blob.presignCalls)
			}
			if tt.rangeCalls > 0 && (blob.rangeStart != 1 || blob.rangeEnd != 3 || rec.Header().Get("Content-Length") != "3") {
				t.Fatalf("range = %d-%d, headers = %v", blob.rangeStart, blob.rangeEnd, rec.Header())
			}
			if tt.presignCalls > 0 && (rec.Header().Get("Location") != "https://storage.example.test/signed" ||
				rec.Header().Get("X-Arka-Offload") != "presign" || rec.Header().Get("Cache-Control") != "private, no-store" ||
				blob.presignTTL != 2*time.Minute) {
				t.Fatalf("redirect headers = %v, TTL = %v", rec.Header(), blob.presignTTL)
			}
		})
	}
	if metrics := k.Metrics().Summary(); metrics.PresignRedirects != 1 {
		t.Fatalf("presign metrics = %+v", metrics)
	}
	if len(store.audit) != 1 {
		t.Fatalf("audit events = %d, want 1", len(store.audit))
	}
	event := store.audit[0]
	var detail presignAuditDetail
	if err := json.Unmarshal(event.Detail, &detail); err != nil {
		t.Fatal(err)
	}
	if event.Action != "asset.download.presign" || event.Actor != "reader" || event.RequestID != "download-request" ||
		event.ResourceID != asset.ID.String() || event.Outcome != "success" || detail.Path != asset.Path || detail.SizeBytes != asset.SizeBytes {
		t.Fatalf("audit event = %+v, detail = %+v", event, detail)
	}
}

func TestKernelProxyCacheTTLRevalidationAndStale(t *testing.T) {
	k, store, _, repo := newV02Runtime()
	now := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)
	k.proxyCache.now = func() time.Time { return now }
	var servedStatus atomic.Int32
	servedStatus.Store(http.StatusNotModified)
	requests := make(chan string, 8)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.URL.Path + " " + r.Header.Get("If-None-Match")
		w.Header().Set("ETag", `"upstream"`)
		w.WriteHeader(int(servedStatus.Load()))
	}))
	defer upstream.Close()
	repo.Upstream = &domain.UpstreamConfig{URL: upstream.URL, CacheTTLSeconds: 3600, MetadataCacheTTLSec: 60, NegativeCacheTTLSec: 10}
	old := now.Add(-2 * time.Minute)
	for _, path := range []string{"release", "index"} {
		store.assets[path] = domain.Asset{Path: path, SHA256: "original", UpstreamETag: `"upstream"`, UpstreamSourceURLHash: proxySourceURLHash(upstream.URL + "/" + path), CachedAt: &old}
	}
	resolve := func(path string, mutable, wantFound bool) domain.Asset {
		t.Helper()
		asset, found, err := k.ResolveProxyAsset(context.Background(), repo, path, spi.ProxyCacheOptions{Mutable: mutable})
		if err != nil || found != wantFound {
			t.Fatalf("resolve %s: asset = %+v, found = %v, err = %v", path, asset, found, err)
		}
		return asset
	}
	if asset := resolve("release", false, true); !asset.CachedAt.Equal(old) {
		t.Fatal("artifact should remain fresh for the longer TTL")
	}
	if asset := resolve("index", true, true); asset.SHA256 != "original" || !asset.CachedAt.Equal(now) {
		t.Fatalf("revalidated asset = %+v", asset)
	}
	if got := <-requests; got != `/index "upstream"` {
		t.Fatalf("upstream request = %q", got)
	}
	resolve("index", true, true)
	if len(requests) != 0 {
		t.Fatalf("unexpected upstream request: %s", <-requests)
	}
	now = now.Add(time.Minute)
	servedStatus.Store(http.StatusServiceUnavailable)
	if asset := resolve("index", true, true); asset.SHA256 != "original" || !asset.CachedAt.Equal(now.Add(-time.Minute)) {
		t.Fatalf("stale asset = %+v", asset)
	}
	if got := <-requests; got != `/index "upstream"` {
		t.Fatalf("stale upstream request = %q", got)
	}
	servedStatus.Store(http.StatusForbidden)
	resolve("index", true, false)
	if got := <-requests; got != `/index "upstream"` {
		t.Fatalf("upstream request when access has been revoked = %q", got)
	}
	servedStatus.Store(http.StatusNotFound)
	resolve("missing", false, false)
	resolve("missing", false, false)
	resolve("index", true, false)
	resolve("index", true, false)
	if got := len(requests); got != 2 {
		t.Fatalf("404 upstream requests = %d, want 2", got)
	}
	<-requests
	<-requests
	now = now.Add(10 * time.Second)
	resolve("missing", false, false)
	if len(requests) != 1 {
		t.Fatal("negative entry should expire at its TTL boundary")
	}
	if summary := k.Metrics().Summary(); summary.ProxyRevalidated != 1 || summary.ProxyNegativeHits != 2 {
		t.Fatalf("cache metrics = %+v", summary)
	}
}

func TestProxyCacheReturnsPayloadLimitInsteadOfStaleAsset(t *testing.T) {
	k, store, _, repo := newV02Runtime()
	now := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)
	k.proxyCache.now = func() time.Time { return now }
	repo.Upstream = &domain.UpstreamConfig{URL: "https://example.invalid", MetadataCacheTTLSec: 60}
	old := now.Add(-2 * time.Minute)
	store.assets["index"] = domain.Asset{Path: "index", CachedAt: &old}
	limit := &domain.Error{Code: domain.ErrCodeInvalidInput, Status: http.StatusRequestEntityTooLarge, Message: "metadata payload limit exceeded"}
	_, found, err := k.ResolveProxyAsset(t.Context(), repo, "index", spi.ProxyCacheOptions{
		Mutable: true,
		Fetch:   func(context.Context, domain.Repository, string) (*spi.UpstreamResponse, error) { return nil, limit },
	})
	if found || err != limit {
		t.Fatalf("wanted payload rejection, got found=%t, err=%v", found, err)
	}
}

type flightWaitContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (c *flightWaitContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

func TestKernelProxyCacheCoalescesConcurrentMisses(t *testing.T) {
	k, _, _, repo := newV02Runtime()
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		_, _ = io.WriteString(w, "upstream bytes")
	}))
	defer upstream.Close()
	defer unblock()
	repo.Upstream = &domain.UpstreamConfig{URL: upstream.URL}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	results := make(chan proxyFlightResult, 2)
	resolve := func(ctx context.Context) {
		asset, found, err := k.ResolveProxyAsset(ctx, repo, "same-path", spi.ProxyCacheOptions{})
		results <- proxyFlightResult{asset: asset, found: found, err: err}
	}
	go resolve(ctx)
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("upstream did not receive first request")
	}
	follower := &flightWaitContext{Context: ctx, waiting: make(chan struct{})}
	go resolve(follower)
	select {
	case <-follower.waiting:
	case <-ctx.Done():
		t.Fatal("follower did not enter singleflight wait")
	}
	unblock()
	first, second := <-results, <-results
	if calls.Load() != 1 || first.err != nil || second.err != nil || !first.found || !second.found ||
		first.asset.ID.IsZero() || first.asset.ID != second.asset.ID || first.asset.SizeBytes != 14 {
		t.Fatalf("upstream calls = %d, first = %+v, second = %+v", calls.Load(), first, second)
	}
}
