package helm

import (
	"bytes"
	"context"
	"io"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type indexProbe struct {
	*mockRuntime
	opens    atomic.Int32
	archives atomic.Int32
}

func (p *indexProbe) GetAsset(ctx context.Context, repo domain.Repository, path string) (domain.Asset, io.ReadCloser, error) {
	a, rc, err := p.mockRuntime.GetAsset(ctx, repo, path)
	if err == nil {
		p.opens.Add(1)
		if strings.HasSuffix(path, ".tgz") {
			p.archives.Add(1)
		}
	}
	return a, rc, err
}

func indexFixture(t testing.TB) (*Driver, *indexProbe, spi.ProtocolRequest, string) {
	t.Helper()
	rt := &indexProbe{mockRuntime: newMockRuntime()}
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "local", Format: "helm", Type: domain.RepoTypeHosted}
	path := "charts/demo-1.tgz"
	if _, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{Repository: repo, RelPath: path, Body: bytes.NewReader(buildChartTgz(t, "demo", "apiVersion: v2\nname: demo\nversion: 1\n"))}); err != nil {
		t.Fatal(err)
	}
	return New(), rt, spi.ProtocolRequest{Repository: repo, RelPath: "index.yaml", BaseURL: "https://arka.test"}, path
}

func indexResponse(d *Driver, rt spi.Runtime, req spi.ProtocolRequest, etag string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", "/"+req.RelPath, nil)
	if etag != "" {
		r.Header.Set("If-None-Match", etag)
	}
	w := httptest.NewRecorder()
	d.Serve(w, r, req, rt)
	return w
}

func BenchmarkWarmConditionalIndex(b *testing.B) {
	d, rt, req, _ := indexFixture(b)
	warm := indexResponse(d, rt, req, "")
	if warm.Code != 200 {
		b.Fatal(warm.Code)
	}
	tag := warm.Header().Get("ETag")
	rt.opens.Store(0)
	b.ReportAllocs()
	for b.Loop() {
		if got := indexResponse(d, rt, req, tag); got.Code != 304 || got.Body.Len() != 0 {
			b.Fatal(got.Code)
		}
	}
	if rt.opens.Load() != 0 {
		b.Fatal("opened", rt.opens.Load(), "objects")
	}
}

func TestConcurrentColdIndexAndInvalidation(t *testing.T) {
	d, rt, req, path := indexFixture(t)
	const concurrency = 100
	var results [concurrency]*httptest.ResponseRecorder
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range results {
		wg.Go(func() { <-start; results[i] = indexResponse(d, rt, req, "") })
	}
	close(start)
	wg.Wait()
	tag := results[0].Header().Get("ETag")
	for _, r := range results {
		if r.Code != 200 || r.Header().Get("ETag") != tag || tag == "" {
			t.Fatalf("inconsistent status / ETag: %d %v", r.Code, r.Header())
		}
	}
	if n := rt.opens.Load(); n != 1 {
		t.Fatalf("cold opens = %d", n)
	}
	if got := indexResponse(d, rt, req, tag); got.Code != 304 || got.Body.Len() != 0 || rt.opens.Load() != 1 {
		t.Fatalf("warm response = %d opens = %d", got.Code, rt.opens.Load())
	}
	if err := rt.DeleteAsset(t.Context(), req.Repository, path); err != nil {
		t.Fatal(err)
	}
	if got := indexResponse(d, rt, req, tag); got.Code != 200 || got.Header().Get("ETag") == tag {
		t.Fatal(got.Code, got.Header())
	}
}

func TestPersistedGenerationAfterRestart(t *testing.T) {
	d, rt, req, p := indexFixture(t)
	if _, err := d.ReindexRepository(t.Context(), rt, req.Repository); err != nil {
		t.Fatal(err)
	}
	snapshot, err := rt.HeadAsset(t.Context(), req.Repository, req.RelPath)
	if err != nil || snapshot.UpstreamETag == "" {
		t.Fatal(snapshot, err)
	}
	tag := strconv.Quote(snapshot.SHA256)
	d = New()
	rt.archives.Store(0)
	rt.opens.Store(0)
	if got := indexResponse(d, rt, req, tag); got.Code != 304 || rt.opens.Load() != 0 {
		t.Fatal(got.Code, rt.opens.Load())
	}
	if got := indexResponse(d, rt, req, ""); got.Code != 200 || got.Header().Get("ETag") != tag || rt.archives.Load() != 0 {
		t.Fatal(got.Code, got.Header(), rt.archives.Load())
	}
	if err := rt.DeleteAsset(t.Context(), req.Repository, p); err != nil {
		t.Fatal(err)
	}
	if got := indexResponse(d, rt, req, tag); got.Code != 200 || got.Header().Get("ETag") == tag {
		t.Fatal(got.Code, got.Header())
	}
}

func TestHostedIndexRegeneratesV1Snapshot(t *testing.T) {
	d, rt, req, path := indexFixture(t)
	rev := spi.NewMetadataRevision(req.Repository, "helm-index-v1")
	rev.Repository(req.Repository)
	if _, err := chartInventory(t.Context(), rt, spi.MaintenanceMetadataMember(req.Repository), rev); err != nil {
		t.Fatal(err)
	}
	const legacyIndex = "apiVersion: v1\nentries:\n  demo:\n  - version: 1\n    urls: [old-path.tgz]\n  - version: 1\n    urls: [duplicate.tgz]\n"
	old, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{Repository: req.Repository, RelPath: req.RelPath,
		UpstreamETag: rev.Key(), Body: strings.NewReader(legacyIndex)})
	if err != nil {
		t.Fatal(err)
	}

	got := indexResponse(d, rt, req, strconv.Quote(old.SHA256))
	entries := parseIndexYAML(got.Body.Bytes())["demo"]
	if got.Code != 200 || len(entries) != 1 || len(entries[0].URLs) != 1 || entries[0].URLs[0] != path {
		t.Fatalf("index with v1 snapshot present = %d %s", got.Code, got.Body)
	}
	if n := rt.archives.Load(); n != 1 {
		t.Fatalf("opened %d archives while rebuilding v1 snapshot", n)
	}
}
