package golang

import (
	"context"
	"fmt"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type ageRuntime struct {
	*mockRuntime
	policy core.ProxyPolicy
}

func (r *ageRuntime) RepositoryProxyPolicy(domain.Repository) core.ProxyPolicy { return r.policy }
func ageRequest(d *Driver, rt spi.Runtime, repo domain.Repository, p string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	d.Serve(w, httptest.NewRequest("GET", "/"+p, nil), spi.ProtocolRequest{Repository: repo, RelPath: p}, rt)
	return w
}

func TestGoCooldownListLatestAndCachedArchive(t *testing.T) {
	rt := &ageRuntime{newMockRuntime(), core.ProxyPolicy{MinimumReleaseAgeMinutes: 60}}
	repo := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeProxy, Name: "go"}
	const module = "test.dev/demo"
	seed := func(p, data string) {
		_, err := rt.PutAsset(context.Background(), spi.PutAssetRequest{Repository: repo, RelPath: module + "/" + p, Body: strings.NewReader(data)})
		if err != nil {
			t.Fatal(err)
		}
	}
	seed("@v/list", "v1.0.0\nv2.0.0\nv3.0.0")
	seed("@latest", `{"Version":"v2.0.0"}`)
	seed("@v/v1.0.0.info", `{"Version":"v1.0.0","Time":"2000-01-01T00:00:00Z"}`)
	seed("@v/v2.0.0.info", fmt.Sprintf(`{"Version":"v2.0.0","Time":%q}`, time.Now().UTC().Format(time.RFC3339)))
	seed("@v/v3.0.0.info", `{"Version":"v3.0.0"}`)
	seed("@v/v2.0.0.zip", "cached")
	d := New()
	for _, p := range []string{"@v/list", "@latest"} {
		w := ageRequest(d, rt, repo, module+"/"+p)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "v1.0.0") || strings.Contains(w.Body.String(), "v2.0.0") {
			t.Fatal(p, w.Code, w.Body.String())
		}
	}
	for _, v := range []string{"v2.0.0", "v3.0.0"} {
		for _, ext := range []string{"info", "mod", "zip"} {
			w := ageRequest(d, rt, repo, module+"/@v/"+v+"."+ext)
			if w.Code != 403 || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatal(v, ext, w.Code, w.Body.String())
			}
		}
	}
	seed("@v/list", "v2.0.0")
	if w := ageRequest(d, rt, repo, module+"/@latest"); w.Code != 404 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(w.Code, w.Body.String())
	}
}
