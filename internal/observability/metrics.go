package observability

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

var defaultBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

// StorageSnapshot represents point-in-time storage gauges scraped on /metrics requests.
type StorageSnapshot struct {
	Repositories int64
	Artifacts    int64
	Assets       int64
	UniqueBlobs  int64
	TotalBytes   int64
	RepoStats    []RepoStorageMetric
}

// RepoStorageMetric holds per-repository storage gauge values.
type RepoStorageMetric struct {
	Name       string
	Format     string
	Type       string
	AssetCount int64
	TotalBytes int64
}

// SummarySnapshot exposes structured live counters for /api/v1/observability/status.
type SummarySnapshot struct {
	HTTPRequestsTotal uint64
	ProxyCacheHits    uint64
	ProxyCacheMisses  uint64
	ProxyRevalidated  uint64
	ProxyNegativeHits uint64
	PresignRedirects  uint64
	RangeRequests     uint64
	NotModifiedCount  uint64
	BlobStoreErrors   uint64
	GCReclaimedBytes  uint64
	GCDeletedBlobs    uint64
}

type histogram struct {
	buckets []float64
	counts  []uint64
	sum     float64
	count   uint64
}

func newHistogram() *histogram {
	return &histogram{
		buckets: defaultBuckets,
		counts:  make([]uint64, len(defaultBuckets)),
	}
}

func (h *histogram) observe(v float64) {
	h.count++
	h.sum += v
	for i, upper := range h.buckets {
		if v <= upper {
			h.counts[i]++
		}
	}
}

// Metrics is a zero-dependency Prometheus text-exposition collector for Arka.
type Metrics struct {
	mu sync.Mutex

	httpRequests       map[string]uint64
	httpDurations      map[string]*histogram
	proxyCache         map[string]uint64
	proxyUpstream      map[string]*histogram
	blobOps            map[string]uint64
	blobDurations      map[string]*histogram
	presignRedir       map[string]uint64
	licenseEvaluations map[string]uint64
	jobDurations       map[string]*histogram
	jobQueueFn         func(context.Context) (int64, int64, error)

	totalHTTPRequests atomic.Uint64
	proxyHits         atomic.Uint64
	proxyMisses       atomic.Uint64
	proxyRevalidated  atomic.Uint64
	proxyNegativeHits atomic.Uint64
	presignTotal      atomic.Uint64
	rangeTotal        atomic.Uint64
	notModifiedTotal  atomic.Uint64
	blobErrorsTotal   atomic.Uint64
	gcReclaimedBytes  atomic.Uint64
	gcDeletedBlobs    atomic.Uint64

	storageFn func(ctx context.Context) (StorageSnapshot, error)
}

func NewMetrics() *Metrics {
	return &Metrics{
		httpRequests:       make(map[string]uint64),
		httpDurations:      make(map[string]*histogram),
		proxyCache:         make(map[string]uint64),
		proxyUpstream:      make(map[string]*histogram),
		blobOps:            make(map[string]uint64),
		blobDurations:      make(map[string]*histogram),
		presignRedir:       make(map[string]uint64),
		licenseEvaluations: make(map[string]uint64),
		jobDurations:       make(map[string]*histogram),
	}
}

// SetStorageScraper registers a callback queried lazily on Prometheus scrapes for live storage gauges.
func (m *Metrics) SetStorageScraper(fn func(ctx context.Context) (StorageSnapshot, error)) {
	m.mu.Lock()
	m.storageFn = fn
	m.mu.Unlock()
}

func (m *Metrics) RecordLicenseEvaluation(mode, outcome string) {
	if m == nil {
		return
	}
	key := fmt.Sprintf(`mode="%s",outcome="%s"`, escapeLabel(mode), escapeLabel(outcome))
	m.mu.Lock()
	m.licenseEvaluations[key]++
	m.mu.Unlock()
}

func (m *Metrics) ObserveHTTPRequest(plane, format, repoType, method string, status int, dur time.Duration) {
	if m == nil {
		return
	}
	sc := statusClass(status)
	reqKey := fmt.Sprintf(`plane="%s",format="%s",repo_type="%s",method="%s",status_class="%s"`,
		escapeLabel(plane), escapeLabel(format), escapeLabel(repoType), escapeLabel(method), sc)
	histKey := fmt.Sprintf(`plane="%s",format="%s",repo_type="%s"`,
		escapeLabel(plane), escapeLabel(format), escapeLabel(repoType))

	m.totalHTTPRequests.Add(1)
	if status == http.StatusPartialContent {
		m.rangeTotal.Add(1)
	} else if status == http.StatusNotModified {
		m.notModifiedTotal.Add(1)
	}

	m.mu.Lock()
	m.httpRequests[reqKey]++
	h, ok := m.httpDurations[histKey]
	if !ok {
		h = newHistogram()
		m.httpDurations[histKey] = h
	}
	h.observe(dur.Seconds())
	m.mu.Unlock()
}

func (m *Metrics) RecordProxyCache(format, result string) {
	if m == nil {
		return
	}
	switch result {
	case "hit":
		m.proxyHits.Add(1)
	case "miss", "miss_not_found":
		m.proxyMisses.Add(1)
	case "revalidated":
		m.proxyRevalidated.Add(1)
	case "negative_hit":
		m.proxyNegativeHits.Add(1)
	}
	key := fmt.Sprintf(`format="%s",result="%s"`, escapeLabel(format), escapeLabel(result))
	m.mu.Lock()
	m.proxyCache[key]++
	m.mu.Unlock()
}

func (m *Metrics) ObserveProxyUpstream(format string, status int, dur time.Duration) {
	if m == nil {
		return
	}
	key := fmt.Sprintf(`format="%s",status_class="%s"`, escapeLabel(format), statusClass(status))
	m.mu.Lock()
	h, ok := m.proxyUpstream[key]
	if !ok {
		h = newHistogram()
		m.proxyUpstream[key] = h
	}
	h.observe(dur.Seconds())
	m.mu.Unlock()
}

func (m *Metrics) ObserveBlobOp(driver, op string, err error, dur time.Duration) {
	if m == nil {
		return
	}
	outcome := "ok"
	if err != nil {
		outcome = "error"
		m.blobErrorsTotal.Add(1)
	}
	opKey := fmt.Sprintf(`driver="%s",op="%s",outcome="%s"`, escapeLabel(driver), escapeLabel(op), outcome)
	histKey := fmt.Sprintf(`driver="%s",op="%s"`, escapeLabel(driver), escapeLabel(op))
	m.mu.Lock()
	m.blobOps[opKey]++
	h, ok := m.blobDurations[histKey]
	if !ok {
		h = newHistogram()
		m.blobDurations[histKey] = h
	}
	h.observe(dur.Seconds())
	m.mu.Unlock()
}

func (m *Metrics) RecordPresignRedirect(format string) {
	if m == nil {
		return
	}
	m.presignTotal.Add(1)
	key := fmt.Sprintf(`format="%s"`, escapeLabel(format))
	m.mu.Lock()
	m.presignRedir[key]++
	m.mu.Unlock()
}

func (m *Metrics) RecordBlobGC(deletedBlobs, reclaimedBytes int64) {
	if m == nil {
		return
	}
	if deletedBlobs > 0 {
		m.gcDeletedBlobs.Add(uint64(deletedBlobs))
	}
	if reclaimedBytes > 0 {
		m.gcReclaimedBytes.Add(uint64(reclaimedBytes))
	}
}

func (m *Metrics) Summary() SummarySnapshot {
	if m == nil {
		return SummarySnapshot{}
	}
	return SummarySnapshot{
		HTTPRequestsTotal: m.totalHTTPRequests.Load(),
		ProxyCacheHits:    m.proxyHits.Load(),
		ProxyCacheMisses:  m.proxyMisses.Load(),
		ProxyRevalidated:  m.proxyRevalidated.Load(),
		ProxyNegativeHits: m.proxyNegativeHits.Load(),
		PresignRedirects:  m.presignTotal.Load(),
		RangeRequests:     m.rangeTotal.Load(),
		NotModifiedCount:  m.notModifiedTotal.Load(),
		BlobStoreErrors:   m.blobErrorsTotal.Load(),
		GCReclaimedBytes:  m.gcReclaimedBytes.Load(),
		GCDeletedBlobs:    m.gcDeletedBlobs.Load(),
	}
}

// Handler renders Prometheus 0.0.4 text exposition format.
func (m *Metrics) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var b strings.Builder
		m.writePrometheus(&b, r.Context())
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, b.String())
		}
	})
}

func (m *Metrics) writePrometheus(b *strings.Builder, ctx context.Context) {
	m.mu.Lock()
	httpReqs := copyCounterMap(m.httpRequests)
	httpDurs := copyHistMap(m.httpDurations)
	proxyCache := copyCounterMap(m.proxyCache)
	proxyUp := copyHistMap(m.proxyUpstream)
	blobOps := copyCounterMap(m.blobOps)
	blobDurs := copyHistMap(m.blobDurations)
	presigns := copyCounterMap(m.presignRedir)
	licenseEvaluations := copyCounterMap(m.licenseEvaluations)
	storageFn := m.storageFn
	jobQueueFn := m.jobQueueFn
	jobDurs := copyHistMap(m.jobDurations)
	m.mu.Unlock()

	writeCounterSection(b, "arka_http_requests_total", "Total HTTP requests processed by Arka.", httpReqs)
	writeHistSection(b, "arka_http_request_duration_seconds", "HTTP request latency in seconds.", httpDurs)
	writeCounterSection(b, "arka_proxy_cache_requests_total", "Proxy cache lookup outcomes (hit, miss, revalidated, negative_hit, stale, error).", proxyCache)
	writeHistSection(b, "arka_proxy_upstream_duration_seconds", "Upstream proxy HTTP request latency in seconds.", proxyUp)
	writeCounterSection(b, "arka_blobstore_operations_total", "BlobStore operation counts by driver, operation, and outcome.", blobOps)
	writeHistSection(b, "arka_blobstore_operation_duration_seconds", "BlobStore operation latency in seconds.", blobDurs)
	writeCounterSection(b, "arka_presign_redirects_total", "Total 302 presigned storage offload redirects issued.", presigns)
	writeCounterSection(b, "arka_license_policy_evaluations_total", "Download license policy evaluations by mode and outcome.", licenseEvaluations)

	fmt.Fprintf(b, "# HELP arka_http_range_requests_total Total HTTP 206 Partial Content responses.\n")
	fmt.Fprintf(b, "# TYPE arka_http_range_requests_total counter\n")
	fmt.Fprintf(b, "arka_http_range_requests_total %d\n", m.rangeTotal.Load())

	fmt.Fprintf(b, "# HELP arka_http_not_modified_total Total HTTP 304 Not Modified conditional responses.\n")
	fmt.Fprintf(b, "# TYPE arka_http_not_modified_total counter\n")
	fmt.Fprintf(b, "arka_http_not_modified_total %d\n", m.notModifiedTotal.Load())

	fmt.Fprintf(b, "# HELP arka_gc_deleted_blobs_total Total unreferenced blobs deleted by Blob GC.\n")
	fmt.Fprintf(b, "# TYPE arka_gc_deleted_blobs_total counter\n")
	fmt.Fprintf(b, "arka_gc_deleted_blobs_total %d\n", m.gcDeletedBlobs.Load())

	fmt.Fprintf(b, "# HELP arka_gc_reclaimed_bytes_total Total physical bytes reclaimed by Blob GC.\n")
	fmt.Fprintf(b, "# TYPE arka_gc_reclaimed_bytes_total counter\n")
	fmt.Fprintf(b, "arka_gc_reclaimed_bytes_total %d\n", m.gcReclaimedBytes.Load())

	writeHistSection(b, "arka_async_job_attempt_duration_seconds", "Async worker execution time by job kind and attempt outcome.", jobDurs)
	fmt.Fprintln(b, "# HELP arka_async_job_queue_depth Current number of durable jobs by active status.")
	fmt.Fprintln(b, "# TYPE arka_async_job_queue_depth gauge")
	if jobQueueFn != nil {
		if queued, running, err := jobQueueFn(ctx); err == nil {
			fmt.Fprintf(b, "arka_async_job_queue_depth{status=\"queued\"} %d\n", queued)
			fmt.Fprintf(b, "arka_async_job_queue_depth{status=\"running\"} %d\n", running)
		}
	}
	writeRuntimeMetrics(b)

	if storageFn != nil {
		if snap, err := storageFn(ctx); err == nil {
			fmt.Fprintf(b, "# HELP arka_storage_repositories Current total repositories.\n# TYPE arka_storage_repositories gauge\narka_storage_repositories %d\n", snap.Repositories)
			fmt.Fprintf(b, "# HELP arka_storage_artifacts Current total logical artifacts.\n# TYPE arka_storage_artifacts gauge\narka_storage_artifacts %d\n", snap.Artifacts)
			fmt.Fprintf(b, "# HELP arka_storage_assets Current total addressable assets.\n# TYPE arka_storage_assets gauge\narka_storage_assets %d\n", snap.Assets)
			fmt.Fprintf(b, "# HELP arka_storage_unique_blobs Current deduplicated blobs.\n# TYPE arka_storage_unique_blobs gauge\narka_storage_unique_blobs %d\n", snap.UniqueBlobs)
			fmt.Fprintf(b, "# HELP arka_storage_total_bytes Current total deduplicated storage bytes.\n# TYPE arka_storage_total_bytes gauge\narka_storage_total_bytes %d\n", snap.TotalBytes)
			if len(snap.RepoStats) > 0 {
				fmt.Fprintf(b, "# HELP arka_repository_bytes Logical asset bytes stored per repository.\n# TYPE arka_repository_bytes gauge\n")
				for _, rs := range snap.RepoStats {
					fmt.Fprintf(b, "arka_repository_bytes{repository=\"%s\",format=\"%s\",type=\"%s\"} %d\n",
						escapeLabel(rs.Name), escapeLabel(rs.Format), escapeLabel(rs.Type), rs.TotalBytes)
				}
				fmt.Fprintf(b, "# HELP arka_repository_assets Asset count stored per repository.\n# TYPE arka_repository_assets gauge\n")
				for _, rs := range snap.RepoStats {
					fmt.Fprintf(b, "arka_repository_assets{repository=\"%s\",format=\"%s\",type=\"%s\"} %d\n",
						escapeLabel(rs.Name), escapeLabel(rs.Format), escapeLabel(rs.Type), rs.AssetCount)
				}
			}
		}
	}
}

func writeCounterSection(b *strings.Builder, name, help string, data map[string]uint64) {
	fmt.Fprintf(b, "# HELP %s %s\n# TYPE %s counter\n", name, help, name)
	keys := make([]string, 0, len(data))
	for k := range data {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(b, "%s{%s} %d\n", name, k, data[k])
	}
}

func writeHistSection(b *strings.Builder, name, help string, data map[string]*histogram) {
	fmt.Fprintf(b, "# HELP %s %s\n# TYPE %s histogram\n", name, help, name)
	keys := make([]string, 0, len(data))
	for k := range data {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		h := data[k]
		for i, upper := range h.buckets {
			fmt.Fprintf(b, "%s_bucket{%s,le=\"%s\"} %d\n", name, k, strconv.FormatFloat(upper, 'f', -1, 64), h.counts[i])
		}
		fmt.Fprintf(b, "%s_bucket{%s,le=\"+Inf\"} %d\n", name, k, h.count)
		fmt.Fprintf(b, "%s_sum{%s} %s\n", name, k, strconv.FormatFloat(h.sum, 'f', 6, 64))
		fmt.Fprintf(b, "%s_count{%s} %d\n", name, k, h.count)
	}
}

func copyCounterMap(src map[string]uint64) map[string]uint64 {
	out := make(map[string]uint64, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func copyHistMap(src map[string]*histogram) map[string]*histogram {
	out := make(map[string]*histogram, len(src))
	for k, h := range src {
		cp := &histogram{
			buckets: h.buckets,
			counts:  append([]uint64(nil), h.counts...),
			sum:     h.sum,
			count:   h.count,
		}
		out[k] = cp
	}
	return out
}

func statusClass(status int) string {
	switch {
	case status >= 500:
		return "5xx"
	case status >= 400:
		return "4xx"
	case status >= 300:
		return "3xx"
	case status >= 200:
		return "2xx"
	default:
		return "other"
	}
}

func escapeLabel(v string) string {
	v = strings.ReplaceAll(v, `\`, `\\`)
	v = strings.ReplaceAll(v, `"`, `\"`)
	v = strings.ReplaceAll(v, "\n", `\n`)
	return v
}

// InstrumentBlobStore records latency and errors while preserving optional
// download, upload staging and generation inventory capabilities.
func InstrumentBlobStore(bs spi.BlobStore, m *Metrics, tr *Tracer) spi.BlobStore {
	if bs == nil || (m == nil && tr == nil) {
		return bs
	}
	if _, wrapped := bs.(interface{ instrumented() }); wrapped {
		return bs
	}
	base := &instrumentedBlobStore{inner: bs, metrics: m, tracer: tr}
	p, hasPresign := bs.(spi.PresignableBlobStore)
	rg, hasRange := bs.(spi.RangeBlobStore)
	var observed observedBlobStore = base
	switch {
	case hasPresign && hasRange:
		observed = &instrumentedFullBlobStore{instrumentedBlobStore: base, presign: p, ranged: rg}
	case hasPresign:
		observed = &instrumentedPresignBlobStore{instrumentedBlobStore: base, presign: p}
	case hasRange:
		observed = &instrumentedRangeBlobStore{instrumentedBlobStore: base, ranged: rg}
	}
	inventory, _ := bs.(spi.GenerationObjectInventory)
	staging, _ := bs.(spi.StagingStore)
	return withStorageCapabilities(observed, inventory, staging)
}

type instrumentedBlobStore struct {
	inner   spi.BlobStore
	metrics *Metrics
	tracer  *Tracer
}

func (*instrumentedBlobStore) instrumented() {}

func (b *instrumentedBlobStore) Driver() string { return b.inner.Driver() }

func (b *instrumentedBlobStore) Put(ctx context.Context, r io.Reader) (spi.BlobDigest, error) {
	return b.observePut(ctx, func(ctx context.Context) (spi.BlobDigest, error) { return b.inner.Put(ctx, r) })
}

func (b *instrumentedBlobStore) PutWithKey(ctx context.Context, r io.Reader, prepare func(spi.BlobDigest) (string, error)) (spi.BlobDigest, error) {
	keyed, ok := b.inner.(spi.KeyedBlobStore)
	if !ok {
		return spi.BlobDigest{}, domain.InvalidState("blob storage does not support immutable object keys")
	}
	return b.observePut(ctx, func(ctx context.Context) (spi.BlobDigest, error) { return keyed.PutWithKey(ctx, r, prepare) })
}

func (b *instrumentedBlobStore) MigrationCopyIdentity() string {
	if inner, ok := b.inner.(spi.VerifiedMigrationBlobCopier); ok {
		return inner.MigrationCopyIdentity()
	}
	return ""
}

func (b *instrumentedBlobStore) CopyVerifiedMigrationBlob(ctx context.Context, source spi.MigrationObjectCopy, key string) (spi.BlobDigest, error) {
	if inner, ok := b.inner.(spi.VerifiedMigrationBlobCopier); ok {
		return b.observePut(ctx, func(ctx context.Context) (spi.BlobDigest, error) {
			return inner.CopyVerifiedMigrationBlob(ctx, source, key)
		})
	}
	return spi.BlobDigest{}, domain.InvalidState("storage does not support staged migration copy")
}

func (b *instrumentedBlobStore) observePut(ctx context.Context, put func(context.Context) (spi.BlobDigest, error)) (spi.BlobDigest, error) {
	ctx, end := b.tracer.StartSpan(ctx, "blobstore.put", SpanAttr{Key: "storage.driver", Value: b.Driver()})
	start := time.Now()
	d, err := put(ctx)
	b.metrics.ObserveBlobOp(b.Driver(), "put", err, time.Since(start))
	end(err)
	return d, err
}

func (b *instrumentedBlobStore) Open(ctx context.Context, sha256Hex string) (io.ReadCloser, error) {
	ctx, end := b.tracer.StartSpan(ctx, "blobstore.open", SpanAttr{Key: "storage.driver", Value: b.Driver()})
	start := time.Now()
	rc, err := b.inner.Open(ctx, sha256Hex)
	b.metrics.ObserveBlobOp(b.Driver(), "open", err, time.Since(start))
	end(err)
	return rc, err
}

func (b *instrumentedBlobStore) Exists(ctx context.Context, sha256Hex string) (bool, error) {
	ctx, end := b.tracer.StartSpan(ctx, "blobstore.exists", SpanAttr{Key: "storage.driver", Value: b.Driver()})
	start := time.Now()
	ok, err := b.inner.Exists(ctx, sha256Hex)
	b.metrics.ObserveBlobOp(b.Driver(), "exists", err, time.Since(start))
	end(err)
	return ok, err
}

func (b *instrumentedBlobStore) Delete(ctx context.Context, sha256Hex string) error {
	ctx, end := b.tracer.StartSpan(ctx, "blobstore.delete", SpanAttr{Key: "storage.driver", Value: b.Driver()})
	start := time.Now()
	err := b.inner.Delete(ctx, sha256Hex)
	b.metrics.ObserveBlobOp(b.Driver(), "delete", err, time.Since(start))
	end(err)
	return err
}

func (b *instrumentedBlobStore) Health(ctx context.Context) error {
	start := time.Now()
	err := b.inner.Health(ctx)
	b.metrics.ObserveBlobOp(b.Driver(), "health", err, time.Since(start))
	return err
}

type instrumentedPresignBlobStore struct {
	*instrumentedBlobStore
	presign spi.PresignableBlobStore
}

func (b *instrumentedPresignBlobStore) PresignGet(ctx context.Context, sha256Hex string, ttl time.Duration) (string, error) {
	ctx, end := b.tracer.StartSpan(ctx, "blobstore.presign_get", SpanAttr{Key: "storage.driver", Value: b.Driver()})
	start := time.Now()
	u, err := b.presign.PresignGet(ctx, sha256Hex, ttl)
	b.metrics.ObserveBlobOp(b.Driver(), "presign", err, time.Since(start))
	end(err)
	return u, err
}

type instrumentedRangeBlobStore struct {
	*instrumentedBlobStore
	ranged spi.RangeBlobStore
}

func (b *instrumentedRangeBlobStore) OpenRange(ctx context.Context, sha256Hex string, startOff, endOff int64) (io.ReadCloser, error) {
	ctx, end := b.tracer.StartSpan(ctx, "blobstore.open_range", SpanAttr{Key: "storage.driver", Value: b.Driver()})
	start := time.Now()
	rc, err := b.ranged.OpenRange(ctx, sha256Hex, startOff, endOff)
	b.metrics.ObserveBlobOp(b.Driver(), "open_range", err, time.Since(start))
	end(err)
	return rc, err
}

type instrumentedFullBlobStore struct {
	*instrumentedBlobStore
	presign spi.PresignableBlobStore
	ranged  spi.RangeBlobStore
}

func (b *instrumentedFullBlobStore) PresignGet(ctx context.Context, sha256Hex string, ttl time.Duration) (string, error) {
	ctx, end := b.tracer.StartSpan(ctx, "blobstore.presign_get", SpanAttr{Key: "storage.driver", Value: b.Driver()})
	start := time.Now()
	u, err := b.presign.PresignGet(ctx, sha256Hex, ttl)
	b.metrics.ObserveBlobOp(b.Driver(), "presign", err, time.Since(start))
	end(err)
	return u, err
}

func (b *instrumentedFullBlobStore) OpenRange(ctx context.Context, sha256Hex string, startOff, endOff int64) (io.ReadCloser, error) {
	ctx, end := b.tracer.StartSpan(ctx, "blobstore.open_range", SpanAttr{Key: "storage.driver", Value: b.Driver()})
	start := time.Now()
	rc, err := b.ranged.OpenRange(ctx, sha256Hex, startOff, endOff)
	b.metrics.ObserveBlobOp(b.Driver(), "open_range", err, time.Since(start))
	end(err)
	return rc, err
}
