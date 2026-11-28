package npm

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func TestScopedPackumentNegotiatesInstallMetadata(t *testing.T) {
	const pkg = "@scope/project"
	const abbreviated = "application/vnd.npm.install-v1+json"
	rt := newMockRuntime()
	rt.upstream["@scope%2fproject"] = func() (*spi.UpstreamResponse, error) {
		raw := `{"name":"@scope/project","readme":"full only","dist-tags":{"latest":"1.0.0"},"time":{"modified":"2025-04-01T00:00:00Z"},
"versions":{"1.0.0":{"name":"@scope/project","version":"1.0.0","scripts":{"postinstall":"node setup.js"},"readme":"full only",
"peerDependenciesMeta":{"core":{"optional":true}},"libc":["musl"],"dist":{"tarball":"https://example.com/@scope/project/-/project-1.0.0.tgz","integrity":"sha512-example"}}}}`
		return &spi.UpstreamResponse{StatusCode: 200, Body: io.NopCloser(strings.NewReader(raw))}, nil
	}
	proxy := domain.Repository{ID: domain.NewRepoID(), Name: "proxy", Type: domain.RepoTypeProxy}
	group := domain.Repository{ID: domain.NewRepoID(), Name: "group", Type: domain.RepoTypeGroup}
	rt.groupMap[group.ID] = []domain.Repository{proxy}
	d := New()
	request := func(method, path, accept, etag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/"+path, nil)
		r.Header.Set("Accept", accept)
		r.Header.Set("If-None-Match", etag)
		w := httptest.NewRecorder()
		d.Serve(w, r, spi.ProtocolRequest{BaseURL: "https://arka.test", Repository: group, RelPath: path}, rt)
		return w
	}
	full := request(http.MethodGet, pkg, "application/json", "")
	small := request(http.MethodGet, "@scope%2fproject", abbreviated+"; q=1.0, application/json; q=0.8, */*", "")
	if small.Code != 200 || small.Header().Get("Content-Type") != abbreviated || small.Header().Get("Vary") != "Accept" {
		t.Fatalf("install metadata response: %d %v", small.Code, small.Header())
	}
	if full.Code != 200 || full.Header().Get("Content-Type") != "application/json" ||
		!strings.Contains(full.Body.String(), "full only") || full.Header().Get("ETag") == small.Header().Get("ETag") {
		t.Fatalf("full metadata response: %d %v %s", full.Code, full.Header(), full.Body)
	}
	for _, field := range []string{`"modified":"2025-04-01T00:00:00Z"`, `"hasInstallScript":true`,
		`"peerDependenciesMeta"`, `"libc":["musl"]`, `"integrity":"sha512-example"`,
		`"tarball":"https://arka.test/repository/group/@scope/project/-/project-1.0.0.tgz"`} {
		if !strings.Contains(small.Body.String(), field) {
			t.Errorf("install metadata lost %s: %s", field, small.Body)
		}
	}
	if strings.Contains(small.Body.String(), "full only") || strings.Contains(small.Body.String(), "setup.js") {
		t.Errorf("install metadata contains full-only fields: %s", small.Body)
	}
	if w := request(http.MethodHead, pkg, abbreviated, small.Header().Get("ETag")); w.Code != 304 || w.Header().Get("Vary") != "Accept" {
		t.Errorf("conditional abbreviated HEAD: %d %v", w.Code, w.Header())
	}
	if w := request(http.MethodGet, pkg, abbreviated+";q=0, application/json", small.Header().Get("ETag")); w.Code != 200 ||
		w.Header().Get("ETag") != full.Header().Get("ETag") {
		t.Errorf("full representation with abbreviated ETag: %d %v", w.Code, w.Header())
	}
}
