package conan

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type packageSearchRuntime struct {
	*mockRuntime
	denied bool
}

func (rt *packageSearchRuntime) Authorize(context.Context, domain.Principal, domain.Repository, domain.Permission) error {
	if rt.denied {
		return domain.Forbidden("repository access denied")
	}
	return nil
}

func (rt *packageSearchRuntime) HeadAsset(ctx context.Context, repo domain.Repository, rel string) (domain.Asset, error) {
	if strings.Contains(rel, "/packages/private/") {
		return domain.Asset{}, domain.Forbidden("package access denied")
	}
	return rt.mockRuntime.HeadAsset(ctx, repo, rel)
}

func (*packageSearchRuntime) CheckDownload(_ context.Context, _ domain.Repository, asset domain.Asset) error {
	if strings.Contains(asset.Path, "/packages/blocked/") {
		return domain.Quarantined("package quarantined")
	}
	return nil
}

func TestPackageSearch(t *testing.T) {
	driver := New()
	rt := &packageSearchRuntime{mockRuntime: newMockRuntime()}
	host := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeHosted}
	proxy := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeProxy}
	group := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeGroup}
	rt.groupMap[group.ID] = []domain.Repository{host, proxy}
	base := "v2/conans/widget/1.2.3/_/_/revisions/"
	search := base + "rrev/search"
	clean, coord, err := driver.ParsePath(search)
	if err != nil || clean != strings.TrimPrefix(search, "v2/") || coord == nil || coord.Name != "widget" {
		t.Fatalf("search path: %q, %+v, %v", clean, coord, err)
	}
	put := func(rev, id, prev, file, data string) {
		t.Helper()
		path := base + rev + "/packages/" + id + "/revisions/" + prev + "/files/" + file
		if _, err := driver.ImportAsset(t.Context(), rt, host, path, "", strings.NewReader(data), ""); err != nil {
			t.Fatal(err)
		}
	}
	put("rrev", "visible", "one", "conaninfo.txt", "[settings]\nos=Windows")
	put("rrev", "visible", "two", "conaninfo.txt", "[settings]\r\nos = Linux\r\n[options]\r\nshared=True\r\n[requires]\r\na/b")
	put("rrev", "empty", "one", "conaninfo.txt", "")
	put("rrev", "private", "one", "conaninfo.txt", "[settings]\nos=Private")
	put("rrev", "blocked", "one", "conaninfo.txt", "[settings]\nos=Quarantined")
	put("rrev", "otherfile", "one", "conan_package.tgz", "binary")
	put("other-recipe", "other", "one", "conaninfo.txt", "[settings]\nos=Other")
	rt.upstream[search] = func() (*spi.UpstreamResponse, error) {
		return &spi.UpstreamResponse{
			StatusCode: http.StatusOK, ContentType: "application/json",
			Body: io.NopCloser(strings.NewReader(`{"upstream":{"settings":{"os":"Macos"}},"visible":{"settings":{"os":"Other"}},"private":{},"blocked":{}}`)),
		}, nil
	}
	call := func(repo domain.Repository, method, path string, status int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		driver.Serve(w, httptest.NewRequest(method, "/"+path, nil), spi.ProtocolRequest{Repository: repo, RelPath: path}, rt)
		if w.Code != status {
			t.Fatalf("%s %s: %d, %s", method, path, w.Code, w.Body)
		}
		return w
	}
	for _, repo := range []domain.Repository{host, group} {
		w := call(repo, http.MethodGet, search, http.StatusOK)
		var configs map[string]packageConfiguration
		want := 2
		if repo.Type == domain.RepoTypeGroup {
			want++
		}
		if err := json.Unmarshal(w.Body.Bytes(), &configs); err != nil || len(configs) != want ||
			configs["visible"].Settings["os"] != "Linux" || configs["visible"].Options["shared"] != "True" {
			t.Fatalf("got %s (%v)", w.Body, err)
		}
		if repo.Type == domain.RepoTypeGroup && configs["upstream"].Settings["os"] != "Macos" {
			t.Fatalf("missing upstream package: %s", w.Body)
		}
	}
	if w := call(host, http.MethodHead, search, http.StatusOK); w.Body.Len() != 0 || w.Header().Get("Content-Length") == "" {
		t.Fatalf("invalid HEAD response: %s, %v", w.Body, w.Header())
	}
	if w := call(host, http.MethodGet, base+"missing/search", http.StatusOK); w.Body.String() != "{}" {
		t.Fatalf("unexpected empty response %q", w.Body.String())
	}
	call(host, http.MethodPut, search, http.StatusMethodNotAllowed)
	rt.denied = true
	call(host, http.MethodGet, search, http.StatusForbidden)
}
