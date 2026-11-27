package pypi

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

func TestPyPIReleaseAgeJSONAndHTML(t *testing.T) {
	rt := &ageRuntime{newMockRuntime(), core.ProxyPolicy{MinimumReleaseAgeMinutes: 120}}
	repo := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeProxy, Name: "pypi"}
	key, _, err := indexOptions(rt, repo, "pkg", true)
	if err != nil {
		t.Fatal(err)
	}
	seed := func(p, data string) {
		_, err := rt.PutAsset(context.Background(), spi.PutAssetRequest{Repository: repo, RelPath: p, Body: strings.NewReader(data)})
		if err != nil {
			t.Fatal(err)
		}
	}
	body := fmt.Sprintf(`{"files":[{"filename":"old.whl","url":"old.whl","upload-time":"2000-01-01T00:00:00Z"},{"filename":"new.whl","url":"new.whl","upload-time":%q},{"filename":"unknown.whl","url":"unknown.whl"}]}`, time.Now().Add(-65*time.Minute).UTC().Format(time.RFC3339))
	seed(key, body)
	for _, name := range []string{"old", "new", "unknown"} {
		seed("packages/pkg/upstream/"+name+".whl", "wheel")
	}
	d := New()
	page := func() *httptest.ResponseRecorder { return ageRequest(d, rt, repo, "simple/pkg/") }
	w := page()
	if w.Code != 200 || !strings.Contains(w.Body.String(), "old.whl") || strings.Contains(w.Body.String(), "new.whl") || strings.Contains(w.Body.String(), "unknown.whl") {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, name := range []string{"new", "unknown"} {
		w := ageRequest(d, rt, repo, "packages/pkg/upstream/"+name+".whl")
		if w.Code != 403 || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	rt.policy.MinimumReleaseAgeMinutes = 60
	w = page()
	if w.Code != 200 || !strings.Contains(w.Body.String(), "new.whl") {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := ageRequest(d, rt, repo, "packages/pkg/upstream/new.whl"); w.Code != 200 || w.Body.String() != "wheel" {
		t.Fatal(w.Code, w.Body.String())
	}
	seed(key, `{"files":[]}`)
	w = page()
	if w.Code != 404 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(w.Code, w.Body.String())
	}
	seed(key, "<html>index</html>")
	w = page()
	if w.Code != 502 || !strings.Contains(w.Body.String(), "PEP 700") || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(w.Code, w.Body.String())
	}
}
