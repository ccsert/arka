package golang

import (
	"bytes"
	"context"
	"crypto/sha256"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type offlineSumDBRuntime struct {
	*mockRuntime
	denied string
}

func (r *offlineSumDBRuntime) RepositoryProxyPolicy(domain.Repository) core.ProxyPolicy {
	return core.ProxyPolicy{OutboundBlocked: true}
}

func (r *offlineSumDBRuntime) ResolveProxyAsset(ctx context.Context, repo domain.Repository, path string, _ spi.ProxyCacheOptions) (domain.Asset, bool, error) {
	if r.denied != "" && path == r.denied {
		return domain.Asset{}, false, domain.Forbidden("test route denied")
	}
	asset, err := r.HeadAsset(ctx, repo, path)
	if domain.IsCode(err, domain.ErrCodeNotFound) {
		err = &domain.Error{Code: domain.ErrCodeUpstreamError, Status: http.StatusServiceUnavailable}
	}
	return asset, err == nil, err
}

func (r *offlineSumDBRuntime) FetchUpstreamWithOptions(context.Context, domain.Repository, string, spi.UpstreamFetchOptions) (*spi.UpstreamResponse, error) {
	panic("offline checksum lookup attempted to fetch upstream")
}

func TestOfflineChecksumUsesCachedWiderHashTile(t *testing.T) {
	const tile = "sumdb/sum.golang.org/tile/8/2/004"
	const exact = tile + ".p/79"
	const wider = tile + ".p/80"
	const dataTile = "sumdb/sum.golang.org/tile/8/data/004"
	rt := &offlineSumDBRuntime{mockRuntime: newMockRuntime()}
	proxy := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeProxy}
	group := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeGroup}
	rt.groupMap[group.ID] = []domain.Repository{proxy}
	d := New()
	want := bytes.Repeat([]byte{0x12}, 79*sha256.Size)
	full := append(bytes.Clone(want), bytes.Repeat([]byte{0xFF}, sha256.Size)...)
	for _, p := range []string{wider, dataTile + ".p/80"} {
		if _, err := rt.PutAsset(context.Background(), spi.PutAssetRequest{
			Repository: proxy, RelPath: p, Body: bytes.NewReader(full),
		}); err != nil {
			t.Fatal(err)
		}
	}
	w := ageRequest(d, rt, group, exact)
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), want) {
		t.Fatalf("cached wider partial: HTTP %d, got %d bytes, want %d", w.Code, w.Body.Len(), len(want))
	}
	for _, p := range []string{tile + ".p/81", dataTile + ".p/79"} {
		if w := ageRequest(d, rt, group, p); w.Code != http.StatusServiceUnavailable {
			t.Errorf("%s: expected cache miss, got HTTP %d", p, w.Code)
		}
	}
	for _, p := range []string{wider, exact} {
		rt.denied = p
		if w := ageRequest(d, rt, group, exact); w.Code != http.StatusForbidden {
			t.Errorf("%s: expected access denied, got HTTP %d", p, w.Code)
		}
	}
	rt.denied = ""
	if _, err := rt.PutAsset(context.Background(), spi.PutAssetRequest{
		Repository: proxy, RelPath: tile, Body: bytes.NewReader(bytes.Repeat([]byte{0xAA}, 256*sha256.Size)),
	}); err != nil {
		t.Fatal(err)
	}
	w = ageRequest(d, rt, proxy, tile+".p/81")
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), bytes.Repeat([]byte{0xAA}, 81*sha256.Size)) {
		t.Errorf("cached full tile: HTTP %d, got %d bytes", w.Code, w.Body.Len())
	}
}

func TestGoChecksumDatabaseThroughProxyAndGroup(t *testing.T) {
	const root = "sumdb/sum.golang.org/"
	const blob = "signed checksum database response"
	rt := &ageRuntime{newMockRuntime(), core.ProxyPolicy{MinimumReleaseAgeMinutes: 60}}
	proxy := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeProxy}
	hosted := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeHosted}
	group := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeGroup}
	rt.groupMap[group.ID] = []domain.Repository{hosted, proxy}
	d := New()
	for _, suffix := range []string{"supported", "latest", "lookup/github.com/!azure/test@v1.0.0",
		"tile/8/3/000.p/4", "tile/8/data/x001/023"} {
		p := root + suffix
		calls := 0
		rt.upstream[p] = func() (*spi.UpstreamResponse, error) {
			calls++
			return &spi.UpstreamResponse{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(blob))}, nil
		}
		if _, err := rt.PutAsset(context.Background(), spi.PutAssetRequest{
			Repository: hosted, RelPath: p, Body: strings.NewReader("hosted bytes"),
		}); err != nil {
			t.Fatal(err)
		}
		for _, repo := range []domain.Repository{group, proxy} {
			w := ageRequest(d, rt, repo, p)
			if w.Code != http.StatusOK || w.Body.String() != blob {
				t.Errorf("%s %s: got %d %q", repo.Type, p, w.Code, w.Body.String())
			}
		}
		if calls != 1 {
			t.Errorf("%s: expected one upstream request, got %d", p, calls)
		}
	}
	for _, p := range []string{root + "tile/8/3/../../secret", root + "lookup/github.com/lib@v1.0.0?redirect=1",
		root + "tile/8/3/000.p/0", root + "arbitrary", "sumdb/@evil.com/latest"} {
		if _, _, err := d.ParsePath(p); err == nil {
			t.Errorf("accepted invalid checksum database path %q", p)
		}
	}
}
