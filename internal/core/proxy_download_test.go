package core

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/internal/storage/fs"
)

type proxyDownloadTestStore struct {
	*runtimeAssetStore
	repo domain.Repository
}

func (s *proxyDownloadTestStore) GetRepository(context.Context, domain.RepoID) (domain.Repository, error) {
	return s.repo, nil
}

type proxyDownloadTestGuard struct{}

func (proxyDownloadTestGuard) AllowUnbufferedDownload(context.Context, domain.Repository) (bool, error) {
	return true, nil
}

func (proxyDownloadTestGuard) CheckDownload(context.Context, domain.Repository, domain.Asset) error {
	return nil
}

func newProxyDownloadTestKernel(t *testing.T, upstream string, client *http.Client) (*Kernel, *proxyDownloadTestStore, *fs.Store) {
	t.Helper()
	repo := domain.Repository{
		ID: domain.NewRepoID(), PoolID: domain.NewPoolID(), Type: domain.RepoTypeProxy, Online: true,
		Upstream: &domain.UpstreamConfig{URL: upstream, StreamingDownloadEnabled: true},
	}
	blobStore, err := fs.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store := &proxyDownloadTestStore{runtimeAssetStore: &runtimeAssetStore{assets: make(map[string]domain.Asset)}, repo: repo}
	k := NewKernel(KernelOptions{Store: store, DefaultPoolID: repo.PoolID, DefaultBlobStore: blobStore,
		DownloadGuard: proxyDownloadTestGuard{}, UpstreamHTTPClient: client})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := k.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	return k, store, blobStore
}

type firstProxyDownloadWriter struct {
	*httptest.ResponseRecorder
	firstWrite  chan struct{}
	rejectWrite <-chan struct{}
}

func (w *firstProxyDownloadWriter) Write(p []byte) (int, error) {
	if w.Body.Len() == 0 {
		close(w.firstWrite)
		if w.rejectWrite != nil {
			<-w.rejectWrite
			return 0, io.ErrClosedPipe
		}
	}
	return w.ResponseRecorder.Write(p)
}

func TestProxyDownloadFillsCacheWhenFirstWaiterLeaves(t *testing.T) {
	for _, reason := range []string{"canceled request", "write error", "blocked writer"} {
		t.Run(reason, func(t *testing.T) {
			const prefix, suffix, path = "first bytes ", "remaining bytes", "package"
			release := make(chan struct{})
			var upstreamCalls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				upstreamCalls.Add(1)
				w.Header().Set("Content-Length", strconv.Itoa(len(prefix+suffix)))
				_, _ = io.WriteString(w, prefix)
				w.(http.Flusher).Flush()
				select {
				case <-release:
					_, _ = io.WriteString(w, suffix)
				case <-r.Context().Done():
				}
			}))
			defer upstream.Close()
			k, store, blobStore := newProxyDownloadTestKernel(t, upstream.URL, nil)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			firstCtx, cancelFirst := context.WithCancel(ctx)
			defer cancelFirst()
			first := &firstProxyDownloadWriter{ResponseRecorder: httptest.NewRecorder(), firstWrite: make(chan struct{})}
			if reason != "canceled request" {
				fail := make(chan struct{})
				first.rejectWrite = fail
				cancelFirst = sync.OnceFunc(func() { close(fail) })
				defer cancelFirst()
			}
			firstResult := make(chan error, 1)
			go func() {
				defer func() {
					if recovered := recover(); recovered != nil {
						firstResult <- fmt.Errorf("stream aborted: %w", recovered.(error))
					}
				}()
				_, err := k.ServeProxyDownload(first, httptest.NewRequestWithContext(firstCtx, http.MethodGet, "/"+path, nil), store.repo, path,
					spi.ProxyCacheOptions{}, spi.ServeAssetOptions{})
				firstResult <- err
			}()
			awaitProxyTest(t, ctx, first.firstWrite)
			secondCtx := &flightWaitContext{Context: ctx, waiting: make(chan struct{})}
			second := httptest.NewRecorder()
			secondResult := make(chan error, 1)
			go func() {
				found, err := k.ServeProxyDownload(second, httptest.NewRequestWithContext(secondCtx, http.MethodGet, "/"+path, nil), store.repo, path,
					spi.ProxyCacheOptions{}, spi.ServeAssetOptions{})
				if err == nil && !found {
					err = errors.New("coalesced download not found")
				}
				secondResult <- err
			}()
			awaitProxyTest(t, ctx, secondCtx.waiting)
			abortFirst := func() {
				cancelFirst()
				if err := awaitProxyTest(t, ctx, firstResult); !errors.Is(err, http.ErrAbortHandler) {
					t.Fatalf("incomplete first response did not abort: %v", err)
				}
			}
			if reason != "blocked writer" {
				abortFirst()
			}
			close(release)
			if err := awaitProxyTest(t, ctx, secondResult); err != nil {
				t.Fatal(err)
			}
			if reason == "blocked writer" {
				abortFirst()
			}
			if upstreamCalls.Load() != 1 || second.Code != http.StatusOK || second.Body.String() != prefix+suffix ||
				second.Header().Get(proxyDownloadModeHeader) != "buffered" {
				t.Fatalf("coalesced response: calls=%d, status=%d, headers=%v, bytes=%q", upstreamCalls.Load(), second.Code, second.Header(), second.Body.String())
			}
			saved, err := store.GetAssetByPath(ctx, store.repo.ID, path)
			if err != nil {
				t.Fatal(err)
			}
			cache, err := blobStore.Open(ctx, saved.SHA256)
			if err != nil {
				t.Fatal(err)
			}
			defer cache.Close()
			payload, err := io.ReadAll(cache)
			if err != nil || string(payload) != prefix+suffix || saved.CachedAt == nil {
				t.Fatalf("cached bytes = %q, asset = %+v, err = %v", payload, saved, err)
			}
		})
	}
}

func TestProxyDownloadStreamsLargeBodyBeyondHeaderTimeout(t *testing.T) {
	client := defaultUpstreamHTTPClient()
	transport := client.Transport.(*http.Transport)
	if client.Timeout <= 2*time.Minute || transport.TLSHandshakeTimeout <= 0 || transport.IdleConnTimeout <= 0 || transport.ResponseHeaderTimeout <= 0 {
		t.Fatalf("upstream client must have phase timeouts and a longer total budget: %+v", client)
	}
	// Scale down the response-header timeout so the regression takes milliseconds.
	transport.ResponseHeaderTimeout = 250 * time.Millisecond
	prefix := strings.Repeat("a", 256<<10)
	suffix := strings.Repeat("z", 768<<10)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(prefix)+len(suffix)))
		_, _ = io.WriteString(w, prefix)
		w.(http.Flusher).Flush()
		timer := time.NewTimer(2 * transport.ResponseHeaderTimeout)
		defer timer.Stop()
		select {
		case <-timer.C:
			_, _ = io.WriteString(w, suffix)
		case <-r.Context().Done():
		}
	}))
	defer upstream.Close()
	k, store, _ := newProxyDownloadTestKernel(t, upstream.URL, client)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	writer := &firstProxyDownloadWriter{ResponseRecorder: httptest.NewRecorder(), firstWrite: make(chan struct{})}
	result := make(chan error, 1)
	go func() {
		_, err := k.ServeProxyDownload(writer, httptest.NewRequestWithContext(ctx, http.MethodGet, "/download", nil), store.repo, "download",
			spi.ProxyCacheOptions{}, spi.ServeAssetOptions{})
		result <- err
	}()
	awaitProxyTest(t, ctx, writer.firstWrite)
	select {
	case err := <-result:
		t.Fatalf("expected the first bytes before the upstream completed: %v", err)
	default:
	}
	if err := awaitProxyTest(t, ctx, result); err != nil {
		t.Fatal(err)
	}
	if writer.Header().Get(proxyDownloadModeHeader) != "streaming" || !bytes.Equal(writer.Body.Bytes(), []byte(prefix+suffix)) {
		t.Fatalf("progressive response: headers=%v, size=%d", writer.Header(), writer.Body.Len())
	}
}
