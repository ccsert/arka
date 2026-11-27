package pypi

import (
	"bytes"
	"context"
	"io"
	"net/http/httptest"
	"strings"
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
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "local", Format: "pypi", Type: domain.RepoTypeHosted}
	path := "packages/demo/1/demo.whl"
	if _, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{Repository: repo, RelPath: path, Body: bytes.NewReader([]byte("demo wheel"))}); err != nil {
		t.Fatal(err)
	}
	return New(), rt, spi.ProtocolRequest{Repository: repo, RelPath: "simple/demo", BaseURL: "https://arka.test"}, path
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

// The walker exposes the whole storage inventory, as in the kernel. Grants can
// change between requests from the same principal, including on the group itself.
type scopedIndex struct {
	*indexProbe
	limited domain.RepoID
	blocked string
}
type scopeKey struct{}

func (p *scopedIndex) ProtocolAssetContext(c context.Context, _ domain.Repository, path string) context.Context {
	return context.WithValue(c, scopeKey{}, path)
}
func (p *scopedIndex) ProtocolDiscoveryContext(c context.Context) context.Context { return c }
func (p *scopedIndex) Authorize(c context.Context, _ domain.Principal, r domain.Repository, _ domain.Permission) error {
	path, scoped := c.Value(scopeKey{}).(string)
	if scoped && r.ID == p.limited && (path == "" || path == p.blocked) {
		return domain.Forbidden("path grant")
	}
	return nil
}
func TestSimpleIndexACLChangesAndNewUpload(t *testing.T) {
	d, probe, req, _ := indexFixture(t)
	req.RelPath = "simple"
	req.Principal = domain.Principal{UserID: domain.NewUserID(), Authenticated: true}
	hidden := "packages/secret/1/private.whl"
	rt := &scopedIndex{indexProbe: probe, blocked: hidden}
	full := indexResponse(d, rt, req, "")
	_, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{Repository: req.Repository, RelPath: hidden, Body: bytes.NewReader([]byte("demo wheel"))})
	if err != nil {
		t.Fatal(err)
	}
	after := indexResponse(d, rt, req, full.Header().Get("ETag"))
	if after.Code != 200 || !strings.Contains(after.Body.String(), "secret") {
		t.Fatal(after.Code, after.Body.String())
	}
	group := domain.Repository{ID: domain.NewRepoID(), Name: "group", Type: domain.RepoTypeGroup}
	rt.groupMap[group.ID] = []domain.Repository{req.Repository}
	for _, repo := range []domain.Repository{req.Repository, group} {
		req.Repository = repo
		rt.limited = domain.RepoID{}
		full := indexResponse(d, rt, req, "")
		if !strings.Contains(full.Body.String(), "secret") {
			t.Fatal(full.Code, full.Body.String())
		}
		rt.limited = repo.ID
		limited := indexResponse(d, rt, req, full.Header().Get("ETag"))
		if limited.Code != 200 || strings.Contains(limited.Body.String(), "secret") || !strings.Contains(limited.Body.String(), "demo") {
			t.Fatal(limited.Code, limited.Body.String())
		}
		req.RelPath = "simple/secret"
		if got := indexResponse(d, rt, req, ""); got.Code != 404 {
			t.Fatal(got.Code, got.Body.String())
		}
		req.RelPath = "simple"
	}
}
