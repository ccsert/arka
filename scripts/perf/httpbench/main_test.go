package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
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

func TestMixedUploadMeasuresOverlappingSmallRequests(t *testing.T) {
	const requests = 12
	allSmall := make(chan struct{})
	largeStarted := make(chan struct{})
	var paths sync.Map
	var small, large atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/repository/bench/bench-") || r.Method != http.MethodPut ||
			r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("wrong publish request: %s %s", r.Method, r.URL.Path)
		}
		if _, duplicate := paths.LoadOrStore(r.URL.Path, true); duplicate {
			t.Errorf("duplicate upload path %s", r.URL.Path)
		}
		switch {
		case strings.Contains(r.URL.Path, "/large-"):
			if large.Add(1) == 2 {
				close(largeStarted)
			}
			select {
			case <-allSmall:
			case <-r.Context().Done():
				return
			}
			checkBody(t, r, 2<<20)
		case strings.Contains(r.URL.Path, "/small-"):
			// Prove both large requests reached the server before small requests complete.
			select {
			case <-largeStarted:
			case <-time.After(3 * time.Second):
				t.Error("large uploads never reached the server")
				return
			}
			checkBody(t, r, 1024)
			if small.Add(1) == requests {
				// Keep the uploads in flight through the last response.
				time.AfterFunc(100*time.Millisecond, func() { close(allSmall) })
			}
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()
	cfg := config{Target: server.URL, Scenario: "mixed-upload", Repo: "bench", Requests: requests,
		Workers: 3, LargeWorkers: 2, SmallBytes: 1024, LargeBytes: 2 << 20}
	got, _, err := mixedUpload(t.Context(), requester{client: server.Client(), token: "test-token",
		base: server.URL}, cfg)
	if err != nil || len(got) != 2 || got[0].Requests != requests || got[0].Samples != requests ||
		got[0].P99MS <= 0 || got[1].Samples < 2 || small.Load() != requests {
		t.Fatalf("result=%+v small=%d error=%v", got, small.Load(), err)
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
		name, wantError string
	}{
		{name: "stable"},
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
					_, _ = io.WriteString(w, `{"status":"ok","version":"1.0.0-rc.1"}`)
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
				Requests: 8, Workers: 3, Storage: "httptest", PostgresVersion: "not-applicable", Timeout: time.Second}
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
			if full.Load() != 9 || conditional.Load() != 8 || report.Metadata.GitCommit == "" ||
				report.Metadata.BuildVersion != "1.0.0-rc.1" || report.Metadata.GoVersion == "" ||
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
