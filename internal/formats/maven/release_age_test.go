package maven

import (
	"context"
	"crypto/sha256"
	"fmt"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type ageRuntime struct {
	*mockMavenRuntime
	policy core.ProxyPolicy
}

func (r *ageRuntime) RepositoryProxyPolicy(domain.Repository) core.ProxyPolicy { return r.policy }
func ageRequest(d *Driver, rt spi.Runtime, repo domain.Repository, p string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	d.Serve(w, httptest.NewRequest("GET", "/"+p, nil), spi.ProtocolRequest{Repository: repo, RelPath: p}, rt)
	return w
}

func (rt *ageRuntime) FetchUpstreamWithOptions(_ context.Context, _ domain.Repository, p string, opts spi.UpstreamFetchOptions) (*spi.UpstreamResponse, error) {
	if opts.Method != "HEAD" {
		return nil, domain.InvalidInput("expected HEAD")
	}
	h := make(http.Header)
	switch p {
	case "org/demo/1/demo-1.pom":
		h.Set("Last-Modified", "Sat, 01 Jan 2000 00:00:00 GMT")
	case "org/demo/2/demo-2.pom":
		h.Set("Last-Modified", time.Now().UTC().Format(http.TimeFormat))
	}
	return &spi.UpstreamResponse{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader(""))}, nil
}

func TestMavenReleaseAgeChecksumsAndSnapshots(t *testing.T) {
	rt := &ageRuntime{newMockMavenRuntime(), core.ProxyPolicy{MinimumReleaseAgeMinutes: 90}}
	repo := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeProxy, Name: "maven"}
	const meta = "org/demo/maven-metadata.xml"
	rt.putWithTime(repo, meta, "application/xml", []byte(`<metadata><groupId>org</groupId><artifactId>demo</artifactId><versioning><latest>3</latest><release>2</release><versions><version>1</version><version>2</version><version>3</version><version>4-SNAPSHOT</version></versions></versioning></metadata>`), time.Now())
	for _, p := range []string{"2/demo-2.jar", "3/demo-3.jar.asc", "2/demo-2.jar.sha256", "4-SNAPSHOT/demo-4.jar", "4-SNAPSHOT/maven-metadata.xml"} {
		rt.putWithTime(repo, "org/demo/"+p, "text/plain", []byte("cached"), time.Now())
	}
	d := New()
	w := ageRequest(d, rt, repo, meta)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "<release>1</release>") || !strings.Contains(w.Body.String(), "<latest>4-SNAPSHOT</latest>") || strings.Contains(w.Body.String(), "<version>2</version>") {
		t.Fatal(w.Code, w.Body.String())
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(w.Body.Bytes()))
	if got := ageRequest(d, rt, repo, meta+".sha256"); got.Body.String() != sum {
		t.Fatal(got.Body.String(), sum)
	}
	for _, p := range []string{"2/demo-2.jar", "2/demo-2.jar.sha256", "3/demo-3.jar.asc"} {
		w := ageRequest(d, rt, repo, "org/demo/"+p)
		if w.Code != 403 || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), p) {
			t.Fatal(p, w.Code, w.Body.String())
		}
	}
	for _, p := range []string{"4-SNAPSHOT/demo-4.jar", "4-SNAPSHOT/maven-metadata.xml"} {
		w := ageRequest(d, rt, repo, "org/demo/"+p)
		if w.Code != 200 || w.Body.String() != "cached" {
			t.Fatal(p, w.Code, w.Body.String())
		}
	}
}
