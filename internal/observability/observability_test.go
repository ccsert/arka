package observability

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func TestPrometheusExposition(t *testing.T) {
	m := NewMetrics()
	m.ObserveHTTPRequest("data", "format", "proxy", "GET", 206, 6*time.Millisecond)
	m.ObserveHTTPRequest("data", "format", "proxy", "HEAD", 304, 2*time.Millisecond)
	m.RecordProxyCache("format", "negative_hit")
	m.RecordPresignRedirect("format")
	m.RecordBlobGC(2, 32)
	m.RecordBlobGC(3, 48)
	m.SetStorageScraper(func(context.Context) (StorageSnapshot, error) {
		return StorageSnapshot{
			Repositories: 1, Artifacts: 2, Assets: 3, UniqueBlobs: 2, TotalBytes: 80,
			RepoStats: []RepoStorageMetric{{Name: "repo\"name", Format: "format", Type: "proxy", AssetCount: 3, TotalBytes: 119}},
		}, nil
	})
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "text/plain; version=0.0.4; charset=utf-8" {
		t.Fatalf("status = %d, headers = %v", rec.Code, rec.Header())
	}
	want := []string{
		"# TYPE arka_http_requests_total counter",
		"# TYPE arka_http_request_duration_seconds histogram",
		`arka_http_requests_total{plane="data",format="format",repo_type="proxy",method="GET",status_class="2xx"} 1`,
		`arka_http_request_duration_seconds_bucket{plane="data",format="format",repo_type="proxy",le="0.005"} 1`,
		`arka_http_request_duration_seconds_bucket{plane="data",format="format",repo_type="proxy",le="+Inf"} 2`,
		`arka_http_request_duration_seconds_sum{plane="data",format="format",repo_type="proxy"} 0.008000`,
		`arka_proxy_cache_requests_total{format="format",result="negative_hit"} 1`,
		`arka_presign_redirects_total{format="format"} 1`,
		"arka_http_range_requests_total 1",
		"arka_http_not_modified_total 1",
		"arka_gc_deleted_blobs_total 5",
		"arka_gc_reclaimed_bytes_total 80",
		"# TYPE arka_storage_total_bytes gauge",
		"arka_storage_total_bytes 80",
		"arka_storage_assets 3",
		"arka_storage_unique_blobs 2",
		`arka_repository_bytes{repository="repo\"name",format="format",type="proxy"} 119`,
		`arka_repository_assets{repository="repo\"name",format="format",type="proxy"} 3`,
	}
	body := "\n" + rec.Body.String()
	for _, line := range want {
		if !strings.Contains(body, "\n"+line+"\n") {
			t.Errorf("missing Prometheus line: %s", line)
		}
	}
	head := httptest.NewRecorder()
	m.Handler().ServeHTTP(head, httptest.NewRequest(http.MethodHead, "/metrics", nil))
	if head.Code != 200 || head.Body.Len() != 0 {
		t.Fatalf("HEAD status = %d, body = %q", head.Code, head.Body.String())
	}
}

type testBlob struct{ spi.BlobStore }

func (testBlob) Driver() string { return "fixture" }

type testBlobWithPresign struct{ testBlob }

func (testBlobWithPresign) PresignGet(_ context.Context, digest string, ttl time.Duration) (string, error) {
	if digest != "digest" || ttl != time.Minute {
		return "", errors.New("unexpected signing parameters")
	}
	return "https://test.invalid/blob", nil
}

type testBlobWithRange struct{ testBlob }

func (testBlobWithRange) OpenRange(_ context.Context, digest string, start, end int64) (io.ReadCloser, error) {
	if digest != "digest" || start != 1 || end != 3 {
		return nil, errors.New("unexpected range parameters")
	}
	return io.NopCloser(strings.NewReader("bcd")), nil
}

type testBlobWithBoth struct {
	testBlobWithPresign
	testBlobWithRange
}

func (testBlobWithBoth) Driver() string { return "fixture" }
func (testBlobWithBoth) Put(context.Context, io.Reader) (spi.BlobDigest, error) {
	return spi.BlobDigest{}, nil
}
func (testBlobWithBoth) Open(context.Context, string) (io.ReadCloser, error) {
	return nil, errors.New("unavailable")
}
func (testBlobWithBoth) Delete(context.Context, string) error         { return nil }
func (testBlobWithBoth) Exists(context.Context, string) (bool, error) { return true, nil }
func (testBlobWithBoth) Health(context.Context) error                 { return nil }

func TestInstrumentBlobStorePreservesCapabilities(t *testing.T) {
	for _, tt := range []struct {
		name               string
		blob               spi.BlobStore
		presign, rangeRead bool
	}{
		{"base", testBlob{}, false, false},
		{"presign only", testBlobWithPresign{}, true, false},
		{"range only", testBlobWithRange{}, false, true},
		{"both", testBlobWithBoth{}, true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m := NewMetrics()
			ctx := context.Background()
			wrapped := InstrumentBlobStore(tt.blob, m, nil)
			if wrappedAgain := InstrumentBlobStore(wrapped, m, nil); wrappedAgain != wrapped {
				t.Fatal("instrumentation should be idempotent")
			}
			presigner, hasPresign := wrapped.(spi.PresignableBlobStore)
			ranger, hasRange := wrapped.(spi.RangeBlobStore)
			if hasPresign != tt.presign || hasRange != tt.rangeRead {
				t.Fatalf("capabilities: presign=%v range=%v", hasPresign, hasRange)
			}
			if hasPresign {
				location, err := presigner.PresignGet(ctx, "digest", time.Minute)
				if location != "https://test.invalid/blob" || err != nil {
					t.Fatalf("presign result = %q, err = %v", location, err)
				}
			}
			if hasRange {
				rc, err := ranger.OpenRange(ctx, "digest", 1, 3)
				if err != nil {
					t.Fatal(err)
				}
				defer rc.Close()
				got, err := io.ReadAll(rc)
				if string(got) != "bcd" || err != nil {
					t.Fatalf("range = %q, err = %v", got, err)
				}
			}
			if tt.presign && tt.rangeRead {
				_, _ = wrapped.Open(ctx, "digest")
				if m.Summary().BlobStoreErrors != 1 {
					t.Fatal("expected the storage error to be recorded")
				}
				rec := httptest.NewRecorder()
				m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
				for _, op := range []string{"presign", "open_range"} {
					if !strings.Contains(rec.Body.String(), `arka_blobstore_operations_total{driver="fixture",op="`+op+`",outcome="ok"} 1`) {
						t.Errorf("missing operation metric for %s", op)
					}
				}
			}
		})
	}
}

func TestTraceparentAndOTLPShutdown(t *testing.T) {
	type tracePayload struct {
		ResourceSpans []struct {
			Resource   struct{ Attributes []otlpAttr }
			ScopeSpans []struct{ Spans []completedSpan }
		}
	}
	received := make(chan tracePayload, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/traces" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("unexpected OTLP request: %s %s headers = %v", r.Method, r.URL.Path, r.Header)
		}
		var data tracePayload
		if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
			t.Errorf("decode OTLP batch: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		received <- data
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	const incoming = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	req := httptest.NewRequest(http.MethodGet, "/asset", nil)
	req.Header.Set("Traceparent", incoming)
	tr := NewTracer("arka-fixture", server.URL)
	if !tr.Enabled() || tr.Endpoint() != server.URL+"/v1/traces" {
		t.Fatalf("unexpected trace endpoint = %s", tr.Endpoint())
	}
	parent := tr.ExtractHTTP(req.Context(), req)
	if got := TraceparentFrom(parent); got != incoming {
		t.Fatalf("extracted traceparent = %q", got)
	}
	first, finishFirst := tr.StartSpan(parent, "protocol.read", SpanAttr{Key: "asset", Value: "fixture"})
	second, finishSecond := tr.StartSpan(first, "storage.open")
	firstHeader := strings.Split(TraceparentFrom(first), "-")
	secondHeader := strings.Split(TraceparentFrom(second), "-")
	if len(firstHeader) != 4 || len(secondHeader) != 4 || firstHeader[1] != secondHeader[1] ||
		firstHeader[1] != strings.Split(incoming, "-")[1] || firstHeader[2] == secondHeader[2] {
		t.Fatalf("propagated child headers = %v and %v", firstHeader, secondHeader)
	}
	finishSecond(errors.New("fixture failure"))
	finishFirst(nil)

	req.Header.Set("Traceparent", strings.TrimSuffix(incoming, "01")+"00")
	unsampled, finishUnsampled := tr.StartSpan(tr.ExtractHTTP(req.Context(), req), "unsampled")
	if got := TraceparentFrom(unsampled); !strings.HasSuffix(got, "-00") {
		t.Fatalf("unsampled traceparent = %q", got)
	}
	finishUnsampled(nil)

	for _, invalid := range []string{
		"ff" + incoming[2:], incoming[:3] + strings.Repeat("0", 32) + incoming[35:],
		incoming[:36] + strings.Repeat("0", 16) + incoming[52:], incoming[:53] + "xz",
		"00-g" + incoming[4:],
	} {
		req.Header.Set("Traceparent", invalid)
		if got := TraceparentFrom(tr.ExtractHTTP(req.Context(), req)); got != "" {
			t.Errorf("invalid traceparent accepted: %q", got)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := tr.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if err := tr.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	var spans []completedSpan
	for len(received) > 0 {
		data := <-received
		for _, block := range data.ResourceSpans {
			if len(block.Resource.Attributes) != 1 || block.Resource.Attributes[0].Key != "service.name" ||
				block.Resource.Attributes[0].Value.StringValue != "arka-fixture" {
				t.Fatalf("exported resource = %+v", block.Resource)
			}
			for _, scope := range block.ScopeSpans {
				spans = append(spans, scope.Spans...)
			}
		}
	}
	if len(spans) != 2 {
		t.Fatalf("exported spans = %+v", spans)
	}
	child, root := spans[0], spans[1]
	if child.Name != "storage.open" || child.TraceID != secondHeader[1] || child.SpanID != secondHeader[2] ||
		child.ParentSpanID != firstHeader[2] || child.Status.Code != 2 || child.Status.Message != "fixture failure" {
		t.Fatalf("child span = %+v", child)
	}
	if root.Name != "protocol.read" || root.SpanID != firstHeader[2] || root.ParentSpanID != "00f067aa0ba902b7" ||
		root.Status.Code != 1 || root.StartTimeUnixNano == "" || root.EndTimeUnixNano == "" ||
		len(root.Attributes) != 1 || root.Attributes[0].Value.StringValue != "fixture" {
		t.Fatalf("root span = %+v", root)
	}
}

type testInventory func(context.Context, time.Time, func(spi.GenerationObject) error) error

func (f testInventory) WalkGenerationObjects(ctx context.Context, before time.Time, visit func(spi.GenerationObject) error) error {
	return f(ctx, before, visit)
}

type testStaging struct {
	action func(context.Context, domain.UploadID, domain.UploadID, []byte) error
}

func (s testStaging) WritePart(ctx context.Context, upload, part domain.UploadID, data []byte) error {
	return s.action(ctx, upload, part, data)
}

func (s testStaging) OpenPart(ctx context.Context, upload, part domain.UploadID) (io.ReadCloser, error) {
	return nil, s.action(ctx, upload, part, nil)
}

func (s testStaging) ClearParts(ctx context.Context, upload domain.UploadID) error {
	return s.action(ctx, upload, domain.UploadID{}, nil)
}

func TestInstrumentBlobStoreCapabilityMatrix(t *testing.T) {
	ctx := t.Context()
	cutoff := time.Now()
	object := spi.GenerationObject{Key: strings.Repeat("a", 96), SizeBytes: 42}
	stop := errors.New("stop after first object")
	inventory := testInventory(func(gotCtx context.Context, before time.Time, visit func(spi.GenerationObject) error) error {
		if gotCtx != ctx || !before.Equal(cutoff) {
			t.Fatal("instrumentation changed inventory arguments")
		}
		return visit(object)
	})
	upload, part := domain.NewUploadID(), domain.NewUploadID()
	var calls []string
	var zero domain.UploadID
	stage := testStaging{func(gotCtx context.Context, gotUpload, gotPart domain.UploadID, data []byte) error {
		if gotCtx != ctx || gotUpload != upload || (gotPart != part && gotPart != zero) {
			t.Fatal("instrumentation changed staging arguments")
		}
		switch {
		case gotPart == zero:
			calls = append(calls, "clear")
		case data != nil:
			calls = append(calls, string(data))
		default:
			calls = append(calls, "open")
		}
		return stop
	}}
	for _, tt := range []struct {
		name                                   string
		raw                                    spi.BlobStore
		presign, rangeRead, inventory, staging bool
	}{
		{"base", testBlob{}, false, false, false, false},
		{"base+inventory", struct {
			testBlob
			testInventory
		}{testBlob{}, inventory}, false, false, true, false},
		{"base+staging", struct {
			testBlob
			testStaging
		}{testBlob{}, stage}, false, false, false, true},
		{"base+inventory+staging", struct {
			testBlob
			testInventory
			testStaging
		}{testBlob{}, inventory, stage}, false, false, true, true},
		{"presign", testBlobWithPresign{}, true, false, false, false},
		{"presign+inventory", struct {
			testBlobWithPresign
			testInventory
		}{testBlobWithPresign{}, inventory}, true, false, true, false},
		{"presign+staging", struct {
			testBlobWithPresign
			testStaging
		}{testBlobWithPresign{}, stage}, true, false, false, true},
		{"presign+inventory+staging", struct {
			testBlobWithPresign
			testInventory
			testStaging
		}{testBlobWithPresign{}, inventory, stage}, true, false, true, true},
		{"range", testBlobWithRange{}, false, true, false, false},
		{"range+inventory", struct {
			testBlobWithRange
			testInventory
		}{testBlobWithRange{}, inventory}, false, true, true, false},
		{"range+staging", struct {
			testBlobWithRange
			testStaging
		}{testBlobWithRange{}, stage}, false, true, false, true},
		{"range+inventory+staging", struct {
			testBlobWithRange
			testInventory
			testStaging
		}{testBlobWithRange{}, inventory, stage}, false, true, true, true},
		{"presign+range", testBlobWithBoth{}, true, true, false, false},
		{"presign+range+inventory", struct {
			testBlobWithBoth
			testInventory
		}{testBlobWithBoth{}, inventory}, true, true, true, false},
		{"presign+range+staging", struct {
			testBlobWithBoth
			testStaging
		}{testBlobWithBoth{}, stage}, true, true, false, true},
		{"presign+range+inventory+staging", struct {
			testBlobWithBoth
			testInventory
			testStaging
		}{testBlobWithBoth{}, inventory, stage}, true, true, true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m := NewMetrics()
			wrapped := InstrumentBlobStore(tt.raw, m, nil)
			if InstrumentBlobStore(wrapped, m, nil) != wrapped {
				t.Fatal("instrumentation should be idempotent")
			}
			_, sign := wrapped.(spi.PresignableBlobStore)
			_, rangeRead := wrapped.(spi.RangeBlobStore)
			walk, hasInventory := wrapped.(spi.GenerationObjectInventory)
			staging, hasStaging := wrapped.(spi.StagingStore)
			if sign != tt.presign || rangeRead != tt.rangeRead || hasInventory != tt.inventory || hasStaging != tt.staging {
				t.Fatalf("capabilities = presign:%v range:%v inventory:%v staging:%v", sign, rangeRead, hasInventory, hasStaging)
			}
			if hasInventory {
				err := walk.WalkGenerationObjects(ctx, cutoff, func(got spi.GenerationObject) error {
					if got != object {
						t.Fatalf("object = %+v, want %+v", got, object)
					}
					return stop
				})
				if !errors.Is(err, stop) {
					t.Fatalf("inventory error = %v, want %v", err, stop)
				}
			}
			if hasStaging {
				calls = nil
				writeErr := staging.WritePart(ctx, upload, part, []byte("write"))
				_, openErr := staging.OpenPart(ctx, upload, part)
				clearErr := staging.ClearParts(ctx, upload)
				if !errors.Is(writeErr, stop) || !errors.Is(openErr, stop) || !errors.Is(clearErr, stop) ||
					!slices.Equal(calls, []string{"write", "open", "clear"}) {
					t.Fatalf("staging calls = %v, errors = %v / %v / %v", calls, writeErr, openErr, clearErr)
				}
			}
		})
	}
}
