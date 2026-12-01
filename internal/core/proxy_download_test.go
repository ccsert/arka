package core

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

func (*firstProxyDownloadWriter) SetWriteDeadline(time.Time) error { return nil }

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

func TestProxyDownloadStoppedTCPReaderReleasesStage(t *testing.T) {
	const path, prefix = "large", "first bytes"
	t.Setenv("TMPDIR", t.TempDir())
	payload := strings.Repeat("artifact", 1<<20)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	release := make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(prefix)+len(payload)))
		_, _ = io.WriteString(w, prefix)
		w.(http.Flusher).Flush()
		select {
		case <-release:
			_, _ = io.WriteString(w, payload)
		case <-r.Context().Done():
		}
	}))
	defer upstream.Close()
	defer resume()
	k, store, _ := newProxyDownloadTestKernel(t, upstream.URL, nil)

	firstDone := make(chan struct{})
	firstAborted := make(chan bool, 1)
	downstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(firstDone)
		defer func() {
			recovered := recover()
			firstAborted <- recovered == http.ErrAbortHandler
			if recovered != nil {
				panic(recovered)
			}
		}()
		_, _ = k.serveProxyDownload(w, r, store.repo, path, spi.ProxyCacheOptions{}, spi.ServeAssetOptions{}, 750*time.Millisecond)
	}))
	downstream.Config.ConnContext = func(ctx context.Context, conn net.Conn) context.Context {
		if err := conn.(*net.TCPConn).SetWriteBuffer(16 << 10); err != nil {
			t.Error(err)
		}
		return ctx
	}
	downstream.Start()
	defer downstream.Close()

	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", downstream.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.(*net.TCPConn).SetReadBuffer(16 << 10); err != nil {
		t.Fatal(err)
	}
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintf(conn, "GET /%s HTTP/1.1\r\nHost: arka.test\r\n\r\n", path); err != nil {
		t.Fatal(err)
	}
	response, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	if response.Header.Get(proxyDownloadModeHeader) != "streaming" {
		t.Fatalf("first response was not streaming: %v", response.Header)
	}
	first := make([]byte, len(prefix))
	if _, err := io.ReadFull(response.Body, first); err != nil || string(first) != prefix {
		t.Fatalf("initial payload: %q, %v", first, err)
	}

	secondCtx := &flightWaitContext{Context: ctx, waiting: make(chan struct{})}
	second := httptest.NewRecorder()
	secondResult := make(chan proxyFlightResult, 1)
	go func() {
		found, err := k.ServeProxyDownload(second, httptest.NewRequestWithContext(secondCtx, http.MethodGet, "/"+path, nil), store.repo, path,
			spi.ProxyCacheOptions{}, spi.ServeAssetOptions{})
		secondResult <- proxyFlightResult{found: found, err: err}
	}()
	awaitProxyTest(t, ctx, secondCtx.waiting)
	resume()
	awaitProxyTest(t, ctx, firstDone)
	if !awaitProxyTest(t, ctx, firstAborted) {
		t.Fatal("stopped TCP reader did not cause the progressive response to abort")
	}
	result := awaitProxyTest(t, ctx, secondResult)
	if result.err != nil || !result.found || !bytes.HasPrefix(second.Body.Bytes(), []byte(prefix)) || second.Body.String()[len(prefix):] != payload {
		t.Fatalf("second response incomplete: found=%v, bytes=%d, err=%v", result.found, second.Body.Len(), result.err)
	}
	staged, err := filepath.Glob(filepath.Join(os.TempDir(), "arka-proxy-download-*"))
	if err != nil || len(staged) != 0 {
		t.Fatalf("staging files remained: %v, %v", staged, err)
	}
}

func TestProxyBodyIdleTimeoutRequiresReadProgress(t *testing.T) {
	const idle = 500 * time.Millisecond
	const first, chunk = "first ", "more "
	for _, tc := range []struct {
		name   string
		stream bool
		custom bool
		stall  bool
	}{
		{name: "buffered slow"},
		{name: "streaming slow", stream: true},
		{name: "buffered stall", stall: true},
		{name: "streaming stall", stream: true, stall: true},
		{name: "custom fetch slow", custom: true},
		{name: "custom fetch stall", custom: true, stall: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstreamCanceled := make(chan struct{})
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, first)
				w.(http.Flusher).Flush()
				if tc.stall {
					<-r.Context().Done()
					close(upstreamCanceled)
					return
				}
				ticker := time.NewTicker(idle / 3)
				defer ticker.Stop()
				for range 4 {
					select {
					case <-r.Context().Done():
						return
					case <-ticker.C:
						_, _ = io.WriteString(w, chunk)
						w.(http.Flusher).Flush()
					}
				}
			}))
			defer upstream.Close()
			k, store, _ := newProxyDownloadTestKernel(t, upstream.URL, nil)
			k.proxyCache.readIdleTimeout = idle
			const path = "body"
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if tc.stream {
				handler := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if _, err := k.ServeProxyDownload(w, r, store.repo, path, spi.ProxyCacheOptions{}, spi.ServeAssetOptions{}); err != nil {
						http.Error(w, err.Error(), http.StatusBadGateway)
					}
				}))
				defer handler.Close()
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, handler.URL+"/"+path, nil)
				if err != nil {
					t.Fatal(err)
				}
				resp, err := handler.Client().Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				body, err := io.ReadAll(resp.Body)
				if tc.stall {
					if err == nil || string(body) != first {
						t.Fatalf("stream stalled without abort: %q, %v", body, err)
					}
				} else if err != nil || string(body) != first+strings.Repeat(chunk, 4) {
					t.Fatalf("slow stream failed: %q, %v", body, err)
				}
				if resp.Header.Get(proxyDownloadModeHeader) != "streaming" {
					t.Fatalf("expected streaming response: %v", resp.Header)
				}
			} else {
				var opts spi.ProxyCacheOptions
				if tc.custom {
					opts.Fetch = func(ctx context.Context, repo domain.Repository, path string) (*spi.UpstreamResponse, error) {
						up, err := k.FetchUpstream(ctx, repo, path)
						if err != nil {
							return nil, err
						}
						defer up.Body.Close()
						payload, err := io.ReadAll(up.Body)
						if err != nil {
							return nil, err
						}
						up.Body = io.NopCloser(bytes.NewReader(payload))
						return up, nil
					}
				}
				asset, found, err := k.ResolveProxyAsset(ctx, store.repo, path, opts)
				if tc.stall {
					if found || !errors.Is(err, errProxyReadIdle) {
						t.Fatalf("stalled response resolved an asset: %+v, %v", asset, err)
					}
				} else if err != nil || !found || asset.SizeBytes != int64(len(first)+4*len(chunk)) {
					t.Fatalf("slow body failed: %+v, %v", asset, err)
				}
			}
			_, err := store.GetAssetByPath(ctx, store.repo.ID, path)
			if tc.stall {
				awaitProxyTest(t, ctx, upstreamCanceled)
				if !domain.IsCode(err, domain.ErrCodeNotFound) {
					t.Fatalf("stalled response reached the cache: %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

type proxyBufferedRecorder struct {
	*httptest.ResponseRecorder
	beforeHeader func()
}

func (w *proxyBufferedRecorder) WriteHeader(status int) {
	w.beforeHeader()
	w.ResponseRecorder.WriteHeader(status)
}

func TestProxyDownloadBuffersWriterWithoutDeadlineSupport(t *testing.T) {
	const path, payload = "artifact", "verified content"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, payload)
	}))
	defer upstream.Close()
	k, store, _ := newProxyDownloadTestKernel(t, upstream.URL, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	recorder := &proxyBufferedRecorder{ResponseRecorder: httptest.NewRecorder(), beforeHeader: func() {
		saved, err := store.GetAssetByPath(ctx, store.repo.ID, path)
		if err != nil || saved.SizeBytes != int64(len(payload)) {
			t.Fatalf("response began before cache publication: %+v, %v", saved, err)
		}
	}}
	found, err := k.ServeProxyDownload(recorder, httptest.NewRequestWithContext(ctx, http.MethodGet, "/"+path, nil),
		store.repo, path, spi.ProxyCacheOptions{}, spi.ServeAssetOptions{})
	if err != nil || !found || recorder.Body.String() != payload ||
		recorder.Header().Get(proxyDownloadModeHeader) != "buffered" ||
		recorder.Header().Get(proxyDownloadReasonHeader) != "write_deadline_unavailable" {
		t.Fatalf("wrong fallback response: found=%v, err=%v, headers=%v, body=%q", found, err, recorder.Header(), recorder.Body.String())
	}
}

func TestProxyBodyIdleTimeoutAbortsStalledRedirect(t *testing.T) {
	redirectCanceled := make(chan struct{})
	var destinationRequests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/destination" {
			destinationRequests.Add(1)
			_, _ = io.WriteString(w, "destination")
			return
		}
		w.Header().Set("Location", "/destination")
		w.Header().Set("Content-Length", "1")
		w.WriteHeader(http.StatusFound)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(redirectCanceled)
	}))
	defer upstream.Close()

	k, store, _ := newProxyDownloadTestKernel(t, upstream.URL, nil)
	k.proxyCache.readIdleTimeout = 100 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()

	up, err := k.FetchUpstream(ctx, store.repo, "redirect")
	if up != nil {
		up.Body.Close()
	}
	if !errors.Is(err, errProxyReadIdle) || ctx.Err() != nil {
		t.Fatalf("stalled redirect should hit the body idle timeout first: %v (context: %v)", err, ctx.Err())
	}
	awaitProxyTest(t, ctx, redirectCanceled)
	if got := destinationRequests.Load(); got != 0 {
		t.Fatalf("stalled redirect made %d destination requests", got)
	}
}

type closeTrackingBody struct {
	io.Reader
	closed atomic.Int32
}

func (b *closeTrackingBody) Close() error {
	b.closed.Add(1)
	return nil
}

func TestProxyIdleTransportClosesRequestBodyWhenStalled(t *testing.T) {
	tr := &proxyIdleTransport{timeout: time.Second}
	tr.stalled.Store(true)
	body := &closeTrackingBody{Reader: strings.NewReader("payload")}
	req := httptest.NewRequest(http.MethodPost, "http://upstream.example/next", body)
	resp, err := tr.RoundTrip(req)
	if resp != nil || !errors.Is(err, errProxyReadIdle) {
		t.Fatalf("expected errProxyReadIdle, got resp=%v err=%v", resp, err)
	}
	if got := body.closed.Load(); got != 1 {
		t.Fatalf("expected stalled RoundTrip to close request body once, got %d", got)
	}
}
