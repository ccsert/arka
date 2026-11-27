package npm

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

func TestPackumentCooldownAndCachedTarballs(t *testing.T) {
	rt := &ageRuntime{newMockRuntime(), core.ProxyPolicy{MinimumReleaseAgeMinutes: 120}}
	repo := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeProxy, Name: "proxy"}
	raw := fmt.Sprintf(`{"name":"a","versions":{"1.0.0":{},"2.0.0":{},"3.0.0":{}},"dist-tags":{"latest":"2.0.0","next":"3.0.0"},"time":{"1.0.0":"2000-01-01T00:00:00Z","2.0.0":%q}}`, time.Now().Add(-65*time.Minute).UTC().Format(time.RFC3339))
	d := New()
	for _, v := range []string{"1.0.0", "2.0.0", "3.0.0"} {
		_, err := d.ImportAsset(context.Background(), rt, repo, "a/-/a-"+v+".tgz", "", strings.NewReader("tgz"), "")
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := d.ImportAsset(context.Background(), rt, repo, "a", "application/json", strings.NewReader(raw), "")
	if err != nil {
		t.Fatal(err)
	}
	w := ageRequest(d, rt, repo, "a")
	if w.Code != 200 || strings.Contains(w.Body.String(), "2.0.0") || !strings.Contains(w.Body.String(), `"latest":"1.0.0"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, v := range []string{"2.0.0", "3.0.0"} {
		w := ageRequest(d, rt, repo, "a/-/a-"+v+".tgz")
		if w.Code != 404 || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(v, w.Code, w.Header())
		}
	}
	rt.policy.MinimumReleaseAgeMinutes = 60
	w = ageRequest(d, rt, repo, "a")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"latest":"2.0.0"`) {
		t.Fatal(w.Body.String())
	}
	w = ageRequest(d, rt, repo, "a/-/a-2.0.0.tgz")
	if w.Code != 200 || w.Body.String() != "tgz" {
		t.Fatal(w.Code, w.Body.String())
	}
}
