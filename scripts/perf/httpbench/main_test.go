package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestParseConfig(t *testing.T) {
	base := []string{"--url", "http://localhost:8080", "--storage", "local", "--postgres-version", "16.14"}
	mixed := append(append([]string{}, base...), "--scenario", "mixed-upload", "--repo", "bench",
		"--large-mib", "2", "--large-workers", "3", "--requests", "5", "--workers", "2")
	cfg, err := parseConfig(mixed)
	if err != nil || cfg.LargeBytes != 2<<20 || cfg.SmallBytes != 1024 || cfg.LargeWorkers != 3 ||
		cfg.Requests != 5 || cfg.Workers != 2 || cfg.Timeout != 2*time.Minute {
		t.Fatalf("mixed config: %+v, %v", cfg, err)
	}
	for _, flags := range [][]string{
		{"--scenario", "unknown"},
		{"--scenario", "mixed-upload", "--repo", "../bench"},
		{"--scenario", "mixed-upload", "--repo", "bench", "--large-mib", "0"},
		{"--scenario", "mixed-upload", "--repo", "bench", "--large-mib", "2147483648"},
		{"--scenario", "hot-index", "--workers", "0", "--index-path", "/repository/apt/index"},
		{"--scenario", "hot-index", "--index-path", "//other.example/index"},
		{"--scenario", "hot-index", "--index-path", "/repository/../index"},
		{"--scenario", "hot-index", "--index-path", "/index", "--url", "http://user:secret@host"},
		{"--scenario", "hot-index", "--index-path", "/index", "--repo", "ignored"},
	} {
		if _, err := parseConfig(append(append([]string{}, base...), flags...)); err == nil {
			t.Errorf("accepted %v", flags)
		}
	}
}

func TestParseConfigLimits(t *testing.T) {
	base := []string{"--url", "http://localhost:8080", "--storage", "fs",
		"--scenario", "mixed-upload", "--repo", "bench"}
	for _, test := range []struct {
		flag string
		max  int
	}{
		{"--requests", maxRequests},
		{"--workers", maxWorkers},
		{"--large-workers", maxLargeWorkers},
		{"--large-mib", maxLargeMiB},
		{"--small-bytes", maxSmallBytes},
	} {
		t.Run(test.flag, func(t *testing.T) {
			if _, err := parseConfig(append(base, test.flag, strconv.Itoa(test.max))); err != nil {
				t.Fatalf("maximum rejected: %v", err)
			}
			for _, value := range []string{strconv.Itoa(test.max + 1), "9223372036854775807"} {
				if _, err := parseConfig(append(base, test.flag, value)); err == nil ||
					!strings.Contains(err.Error(), test.flag) {
					t.Errorf("value %s: expected %s bounds error, got %v", value, test.flag, err)
				}
			}
		})
	}
	if _, err := parseConfig(append(base, "--timeout", "1h1ns")); err == nil || !strings.Contains(err.Error(), "--timeout") {
		t.Fatalf("expected timeout bounds error, got %v", err)
	}
}

func TestMixedUploadExcludesSmallRequestsWhileProxyDelaysLargeTransfer(t *testing.T) {
	const requests = 12
	allSmall := make(chan struct{})
	largeBodyStarted := make(chan struct{})
	var paths sync.Map
	var small, large atomic.Int32
	var firstBody sync.Once
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/repository/bench/bench-") || r.Method != http.MethodPut ||
			r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("wrong publish request: %s %s", r.Method, r.URL.Path)
		}
		if _, duplicate := paths.LoadOrStore(r.URL.Path, true); duplicate {
			t.Errorf("duplicate upload path %s", r.URL.Path)
		}
		if strings.Contains(r.URL.Path, "/large-") {
			large.Add(1)
			var firstByte [1]byte
			if _, err := io.ReadFull(r.Body, firstByte[:]); err != nil {
				t.Errorf("read first large body byte: %v", err)
				return
			}
			firstBody.Do(func() { close(largeBodyStarted) })
			select {
			case <-allSmall:
			case <-r.Context().Done():
				return
			}
			n, err := io.Copy(io.Discard, r.Body)
			if r.ContentLength != 2<<20 || n+1 != 2<<20 || err != nil {
				t.Errorf("large body length=%d read=%d err=%v", r.ContentLength, n+1, err)
			}
		} else {
			checkBody(t, r, 1024)
			if small.Add(1) == requests {
				// Keep the large request open while the client reads this last response.
				time.AfterFunc(100*time.Millisecond, func() { close(allSmall) })
			}
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer origin.Close()
	originURL, err := url.Parse(origin.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(originURL)
	headersSeen, forwardLarge := make(chan struct{}), make(chan struct{})
	var firstHeaders sync.Once
	edge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/health":
			_, _ = io.WriteString(w, `{"status":"ok","version":"fixture"}`)
			return
		case strings.Contains(r.URL.Path, "/large-"):
			if r.Header.Get("Expect") != "100-continue" {
				t.Error("large upload did not ask the HTTP peer to accept its body")
			}
			firstHeaders.Do(func() { close(headersSeen) })
			// No read from r.Body here, so the client is still waiting to begin sending it.
			select {
			case <-forwardLarge:
			case <-r.Context().Done():
				return
			}
		case strings.HasSuffix(r.URL.Path, "/small-0.bin"):
			select {
			case <-headersSeen:
			case <-r.Context().Done():
				return
			}
			if large.Load() != 0 {
				t.Error("large upload reached origin while forwarding was blocked")
			}
		case strings.HasSuffix(r.URL.Path, "/small-1.bin"):
			close(forwardLarge)
			select {
			case <-largeBodyStarted:
			case <-r.Context().Done():
				return
			}
		}
		proxy.ServeHTTP(w, r)
	}))
	defer edge.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cfg := config{Target: edge.URL, Scenario: "mixed-upload", Repo: "bench", Requests: requests,
		Workers: 1, LargeWorkers: 1, SmallBytes: 1024, LargeBytes: 2 << 20,
		Storage: "stub", PostgresVersion: "stub", Timeout: 3 * time.Second}
	var out strings.Builder
	if err := run(ctx, cfg, "test-token", "", &out); err != nil {
		t.Fatal(err)
	}
	var data report
	if err := json.Unmarshal([]byte(out.String()), &data); err != nil {
		t.Fatal(err)
	}
	if data.OverlapMethod != overlapMethod {
		t.Fatalf("missing overlap method: %s", &out)
	}
	got := data.Results
	// The first small PUT completes before forwarding. The second starts before
	// it and finishes after the origin sees the large body. Both must be excluded.
	if len(got) != 2 || got[0].Requests != requests || got[0].Samples != requests-2 ||
		got[0].P99MS <= 0 || got[1].Samples != 1 || small.Load() != requests {
		t.Fatalf("result=%+v small=%d", got, small.Load())
	}
}

func TestLargeUploadWithoutContinue(t *testing.T) {
	for _, test := range []struct {
		name       string
		earlyFinal bool
	}{
		{name: "sends-entire-body-without-100"},
		{name: "early-final-excludes-five-small-requests", earlyFinal: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			const size = 1 << 20
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var active flights
			var smallCount atomic.Int32
			firstResponse, smallDone := make(chan struct{}), make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/large" {
					checkBody(t, r, 1024)
					smallCount.Add(1)
					w.WriteHeader(http.StatusCreated)
					return
				}
				if r.Header.Get("Expect") != "100-continue" || r.ContentLength != size {
					t.Errorf("expected gated upload of %d bytes, got %s and %d", size, r.Header.Get("Expect"), r.ContentLength)
				}
				// Read the socket directly to bypass httptest's automatic 100 Continue.
				conn, wire, err := http.NewResponseController(w).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(4 * time.Second))
				remaining := int64(size)
				if test.earlyFinal {
					if _, err := wire.ReadByte(); err != nil {
						t.Errorf("read first large body byte: %v", err)
						return
					}
					remaining--
					if active.snapshot().count != 1 {
						t.Error("large upload must be active before sending final response")
					}
					_, _ = wire.WriteString("HTTP/1.1 201 Created\r\n")
					if err := wire.Flush(); err != nil {
						t.Error(err)
						return
					}
					// Hold the rest of the final headers so Do cannot return yet.
					select {
					case <-smallDone:
					case <-ctx.Done():
						return
					}
				}
				if n, err := io.CopyN(io.Discard, wire, remaining); err != nil {
					t.Errorf("received %d of %d remaining bytes: %v", n, remaining, err)
					return
				}
				if !test.earlyFinal {
					_, _ = wire.WriteString("HTTP/1.1 201 Created\r\n")
				}
				_, _ = wire.WriteString("Content-Length: 0\r\nConnection: close\r\n\r\n")
				if err := wire.Flush(); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			client := newHTTPClient(2 * time.Second)
			defer client.CloseIdleConnections()
			target := requester{client: client, base: server.URL}
			trace := &httptrace.ClientTrace{GotFirstResponseByte: func() { close(firstResponse) }}
			largeCtx := httptrace.WithClientTrace(ctx, trace)
			largeDone := make(chan error, 1)
			go func() {
				body := &uploadTransfer{Reader: strings.NewReader(strings.Repeat("a", size)), flights: &active}
				_, err := target.request(largeCtx, http.MethodPut, "/large", "", size, body, http.StatusCreated, nil)
				largeDone <- err
			}()
			if test.earlyFinal {
				select {
				case <-firstResponse:
				case <-ctx.Done():
					t.Fatal("client did not see the final response")
				}
				samples, err := measure(ctx, 1, 5, func(ctx context.Context, _ int) (time.Duration, error) {
					return active.sample(func() error {
						body := strings.NewReader(strings.Repeat("b", 1024))
						_, err := target.request(ctx, http.MethodPut, "/small", "", 1024, body, http.StatusCreated, nil)
						return err
					})
				})
				close(smallDone)
				if err != nil || smallCount.Load() != 5 || len(samples) != 0 {
					t.Fatalf("small requests=%d overlapping samples=%d error=%v", smallCount.Load(), len(samples), err)
				}
			}
			select {
			case err := <-largeDone:
				if err != nil {
					t.Fatalf("large upload without 100 Continue: %v", err)
				}
			case <-ctx.Done():
				t.Fatal("large upload did not complete")
			}
			if active.snapshot().count != 0 {
				t.Fatal("large upload remained active after completion")
			}
		})
	}
}

func TestBenchScriptSIGTERMStopsRequests(t *testing.T) {
	const etag = `"fixture-index"`
	var calls atomic.Int32
	started, canceled := make(chan struct{}), make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/health" {
			_, _ = io.WriteString(w, `{"status":"ok","version":"fixture"}`)
			return
		}
		w.Header().Set("ETag", etag)
		switch calls.Add(1) {
		case 1:
			_, _ = io.WriteString(w, "index")
		case 2:
			close(started)
			select {
			case <-r.Context().Done():
				close(canceled)
			case <-release:
			}
		default:
			t.Error("runner issued a subsequent request after TERM")
			http.Error(w, "unexpected request", http.StatusServiceUnavailable)
		}
	}))
	defer server.Close()
	defer close(release)
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "../../bench.sh", "hot-index", "--url", server.URL,
		"--index-path", "/index", "--workers", "1", "--requests", "10", "--timeout", "15s",
		"--storage", "stub", "--postgres-version", "stub")
	cmd.Env = append(os.Environ(), databaseEnv+"=", "ARKA_TOKEN=")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	select {
	case <-started:
	case err := <-exited:
		t.Fatalf("script exited before the first measured request: %v, %s", err, &stderr)
	case <-ctx.Done():
		t.Fatal("script never issued first measured request")
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-exited:
		var status *exec.ExitError
		if !errors.As(err, &status) || status.ExitCode() != 143 || stdout.Len() != 0 {
			t.Fatalf("script exit %v stdout %s stderr %s", err, &stdout, &stderr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("script did not exit after TERM")
	}
	select {
	case <-canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("TERM did not cancel the in-flight request")
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("received %d index requests, want prime plus one measured request", got)
	}
}

func checkBody(t *testing.T, r *http.Request, size int64) {
	t.Helper()
	n, err := io.Copy(io.Discard, r.Body)
	if r.ContentLength != size || n != size || err != nil {
		t.Errorf("body length=%d read=%d err=%v, want %d", r.ContentLength, n, err, size)
	}
}

func TestHotIndexReport(t *testing.T) {
	for _, test := range []struct {
		name, wantError, commit string
	}{
		{name: "stable"},
		{name: "known-server", commit: strings.Repeat("a", 40)},
		{name: "missing-version"},
		{name: "conditional-status", wantError: "expected 304"},
		{name: "changed-index", wantError: "ETag changed"},
		{name: "missing-etag", wantError: "valid ETag"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var full, conditional atomic.Int32
			const etag = `"fixture-index"`
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/health":
					if test.name == "missing-version" {
						_, _ = io.WriteString(w, `{"status":"ok"}`)
					} else {
						_, _ = io.WriteString(w, `{"status":"ok","version":"1.0.0-rc.1"}`)
					}
				case "/repository/apt/index":
					if test.name != "missing-etag" {
						w.Header().Set("ETag", etag)
					}
					if tag := r.Header.Get("If-None-Match"); tag != "" {
						if tag != etag {
							t.Errorf("If-None-Match = %q", tag)
						}
						conditional.Add(1)
						if test.name != "conditional-status" {
							w.WriteHeader(http.StatusNotModified)
							return
						}
					} else {
						if full.Add(1) > 1 && test.name == "changed-index" {
							w.Header().Set("ETag", `"changed"`)
						}
					}
					_, _ = io.WriteString(w, "benchmark index\n")
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			cfg := config{Target: server.URL, Scenario: "hot-index", IndexPath: "/repository/apt/index",
				Requests: 8, Workers: 3, Storage: "httptest", PostgresVersion: "not-applicable",
				ServerCommit: test.commit, Timeout: time.Second}
			var out strings.Builder
			err := run(t.Context(), cfg, "fixture-secret", "", &out)
			if test.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantError) || out.Len() != 0 {
					t.Fatalf("expected %q, got %v and %s", test.wantError, err, &out)
				}
				return
			}
			var report report
			if err != nil || json.Unmarshal([]byte(out.String()), &report) != nil {
				t.Fatalf("run: %v, %s", err, &out)
			}
			wantVersion, wantCommit := "1.0.0-rc.1", "unknown"
			if test.name == "missing-version" {
				wantVersion = "unknown"
			}
			if test.commit != "" {
				wantCommit = test.commit
			}
			if full.Load() != 9 || conditional.Load() != 8 || !commitSHA.MatchString(report.Runner.GitCommit) ||
				report.Runner.GoVersion == "" || report.Runner.OS == "" || report.Runner.Arch == "" ||
				report.Server.Version != wantVersion || report.Server.Commit != wantCommit ||
				report.Server.StorageBackend != "httptest" || report.Server.PostgresSource != "supplied" ||
				report.Parameters.Requests != 8 || report.Parameters.Workers != 3 ||
				report.ETag != etag || report.Results[0].Status != 200 || report.Results[1].Status != 304 ||
				report.Results[1].Samples != 8 || report.Results[1].OpsPerSecond <= 0 ||
				strings.Contains(out.String(), "fixture-secret") {
				t.Fatalf("unexpected report: %s", &out)
			}
		})
	}
}

func TestLatencyReportAndOverlap(t *testing.T) {
	s := summarize("test", 201, 101, []time.Duration{9 * time.Millisecond, 3 * time.Millisecond, time.Millisecond}, time.Second)
	if s.Samples != 3 || s.OpsPerSecond != 3 || s.P50MS != 3 || s.P95MS != 9 || s.P99MS != 9 {
		t.Fatalf("summary: %+v", s)
	}
	var active flights
	idle := active.snapshot()
	active.start()
	first := active.snapshot()
	active.start()
	active.end()
	if !first.overlaps(active.snapshot()) || idle.overlaps(active.snapshot()) {
		t.Fatal("incorrect simultaneous workload detection")
	}
	active.end()
	active.start()
	if first.overlaps(active.snapshot()) {
		t.Fatal("small request crossing an idle interval must be excluded")
	}
}
