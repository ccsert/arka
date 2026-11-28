package golang

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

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
