package rpm

import (
	"bytes"
	"context"
	"io"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type indexProbe struct {
	*testRuntime
	opens    atomic.Int32
	archives atomic.Int32
}

func (p *indexProbe) GetAsset(ctx context.Context, repo domain.Repository, path string) (domain.Asset, io.ReadCloser, error) {
	a, rc, err := p.testRuntime.GetAsset(ctx, repo, path)
	if err == nil {
		p.opens.Add(1)
		if strings.HasSuffix(path, ".rpm") {
			p.archives.Add(1)
		}
	}
	return a, rc, err
}

func indexFixture(t testing.TB) (*Driver, *indexProbe, spi.ProtocolRequest, string) {
	t.Helper()
	rt := &indexProbe{testRuntime: newRuntime()}
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "local", Format: "rpm", Type: domain.RepoTypeHosted}
	path := "packages/demo-1-1.noarch.rpm"
	if _, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{Repository: repo, RelPath: path, Body: bytes.NewReader(rpmPackage("demo", "1", "1", "noarch", "sample"))}); err != nil {
		t.Fatal(err)
	}
	return New(), rt, spi.ProtocolRequest{Repository: repo, RelPath: repomdPath, BaseURL: "https://arka.test"}, path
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

func TestIndexWarmReadsAndDeletion(t *testing.T) {
	d, rt, req, path := indexFixture(t)
	first := indexResponse(d, rt, req, "")
	tag := first.Header().Get("ETag")
	if first.Code != 200 || tag == "" || rt.opens.Load() != 1 {
		t.Fatal(first.Code, first.Header(), rt.opens.Load())
	}
	req.RelPath = "repodata/primary.xml.gz"
	if got := indexResponse(d, rt, req, ""); got.Code != 200 || rt.opens.Load() != 1 {
		t.Fatal(got.Code, rt.opens.Load())
	}
	req.RelPath = repomdPath
	if got := indexResponse(d, rt, req, tag); got.Code != 304 || got.Body.Len() != 0 || rt.opens.Load() != 1 {
		t.Fatal(got.Code, rt.opens.Load())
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

type rotatingSigner struct {
	*indexProbe
	key        string
	signatures int
}

func (s *rotatingSigner) PublicKeyArmored(context.Context, domain.Repository) ([]byte, bool, error) {
	return []byte(s.key), s.key != "", nil
}
func (s *rotatingSigner) SignDetachedASCII(_ context.Context, _ domain.Repository, data []byte) ([]byte, bool, error) {
	s.signatures++
	return append([]byte(s.key), data...), true, nil
}
func (s *rotatingSigner) SignClearsign(c context.Context, r domain.Repository, b []byte) ([]byte, bool, error) {
	return s.SignDetachedASCII(c, r, b)
}

func TestSigningKeyRotationInvalidatesValidator(t *testing.T) {
	d, rt, req, _ := indexFixture(t)
	signer := &rotatingSigner{indexProbe: rt, key: "first"}
	req.RelPath = repomdPath + ".asc"
	first := indexResponse(d, signer, req, "")
	tag := first.Header().Get("ETag")
	if first.Code != 200 || tag == "" {
		t.Fatal(first.Code, first.Body.String())
	}
	if warm := indexResponse(d, signer, req, tag); warm.Code != 304 || signer.signatures != 1 {
		t.Fatal(warm.Code, signer.signatures)
	}
	signer.key = "second"
	if next := indexResponse(d, signer, req, tag); next.Code != 200 || next.Header().Get("ETag") == tag || signer.signatures != 2 {
		t.Fatal(next.Code, next.Header(), signer.signatures)
	}
	signer.key = ""
	if gone := indexResponse(d, signer, req, tag); gone.Code != 404 {
		t.Fatal(gone.Code)
	}
}
