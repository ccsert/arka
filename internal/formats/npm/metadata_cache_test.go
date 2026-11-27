package npm

import (
	"bytes"
	"context"
	"io"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type indexProbe struct {
	*mockRuntime
	opens atomic.Int32
}

func (p *indexProbe) GetAsset(ctx context.Context, repo domain.Repository, path string) (domain.Asset, io.ReadCloser, error) {
	a, rc, err := p.mockRuntime.GetAsset(ctx, repo, path)
	if err == nil {
		p.opens.Add(1)
	}
	return a, rc, err
}

func indexFixture(t testing.TB) (*Driver, *indexProbe, spi.ProtocolRequest, string) {
	t.Helper()
	rt := &indexProbe{mockRuntime: newMockRuntime()}
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "local", Format: "npm", Type: domain.RepoTypeHosted}
	path := "demo/packument.json"
	if _, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{Repository: repo, RelPath: path, Body: bytes.NewReader([]byte(`{"name":"demo","versions":{"1":{"name":"demo"}}}`))}); err != nil {
		t.Fatal(err)
	}
	return New(), rt, spi.ProtocolRequest{Repository: repo, RelPath: "demo", BaseURL: "https://arka.test"}, path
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
	if got := indexResponse(d, rt, req, tag); got.Code != 404 || got.Header().Get("ETag") == tag {
		t.Fatal(got.Code, got.Header())
	}
}

type pathScope struct{}
type scopedRegistry struct {
	*indexProbe
	limited bool
}

func (s *scopedRegistry) ProtocolAssetContext(c context.Context, _ domain.Repository, path string) context.Context {
	return context.WithValue(c, pathScope{}, path)
}
func (s *scopedRegistry) ProtocolDiscoveryContext(c context.Context) context.Context { return c }
func (s *scopedRegistry) Authorize(c context.Context, _ domain.Principal, _ domain.Repository, _ domain.Permission) error {
	p, ok := c.Value(pathScope{}).(string)
	if ok && s.limited && (p == "" || strings.Contains(p, "hidden")) {
		return domain.Forbidden("grant")
	}
	return nil
}
func TestPackumentViewAndBaseURL(t *testing.T) {
	d, probe, req, path := indexFixture(t)
	rt := &scopedRegistry{indexProbe: probe}
	for p, v := range map[string]string{path: `{"name":"demo","versions":{"1":{},"hidden":{}},"dist-tags":{"latest":"hidden","stable":"1"}}`, "demo/-/demo-1.tgz": "same", "demo/-/demo-hidden.tgz": "same"} {
		if _, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{Repository: req.Repository, RelPath: p, Body: strings.NewReader(v)}); err != nil {
			t.Fatal(err)
		}
	}
	full := indexResponse(d, rt, req, "")
	if full.Code != 200 || !strings.Contains(full.Body.String(), "hidden") {
		t.Fatal(full.Code, full.Body.String())
	}
	rt.limited = true
	limited := indexResponse(d, rt, req, full.Header().Get("ETag"))
	if limited.Code != 200 || strings.Contains(limited.Body.String(), "hidden") || !strings.Contains(limited.Body.String(), "demo-1.tgz") {
		t.Fatal(limited.Code, limited.Body.String())
	}
	req.BaseURL = "https://new.example"
	changed := indexResponse(d, rt, req, limited.Header().Get("ETag"))
	if changed.Code != 200 || !strings.Contains(changed.Body.String(), req.BaseURL) {
		t.Fatal(changed.Code, changed.Body.String())
	}
}

func TestPackumentMemberOrderChangesPriority(t *testing.T) {
	d, rt, req, _ := indexFixture(t)
	other := req.Repository
	other.ID = domain.NewRepoID()
	other.Name = "other"
	if _, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{Repository: other, RelPath: "demo/packument.json", Body: strings.NewReader(`{"name":"demo","versions":{"1":{"winner":"other"}}}`)}); err != nil {
		t.Fatal(err)
	}
	group := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeGroup, Format: "npm", Name: "group"}
	first := req.Repository
	req.Repository = group
	rt.groupMap[group.ID] = []domain.Repository{first, other}
	r1 := indexResponse(d, rt, req, "")
	rt.groupMap[group.ID] = []domain.Repository{other, first}
	r2 := indexResponse(d, rt, req, r1.Header().Get("ETag"))
	if r1.Code != 200 || r2.Code != 200 || strings.Contains(r1.Body.String(), "winner") || !strings.Contains(r2.Body.String(), "winner") {
		t.Fatal(r1.Body.String(), r2.Body.String())
	}
}
