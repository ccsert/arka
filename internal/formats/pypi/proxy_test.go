package pypi

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type privateIndexRuntime struct {
	*ageRuntime
	kernel *core.Kernel
}

type indexRoutingStore struct{ spi.Store }

func (indexRoutingStore) RoutingBinding(context.Context, domain.RepoID) (*domain.RoutingRuleID, int64, error) {
	return nil, 0, nil
}
func (indexRoutingStore) ListRoutingRules(context.Context) ([]domain.RoutingRule, error) {
	return nil, nil
}

func (rt *privateIndexRuntime) FetchUpstreamWithOptions(ctx context.Context, repo domain.Repository, p string, opts spi.UpstreamFetchOptions) (*spi.UpstreamResponse, error) {
	return rt.kernel.FetchUpstreamWithOptions(ctx, repo, p, opts)
}

func TestPrivateIndexRootAndNestedFileReferences(t *testing.T) {
	for _, tc := range []struct {
		setting, prefix string
		age             int
	}{{"/", "/private/", 0}, {"/whl/cu121/", "/private/whl/cu121/", 0}, {"/whl/cu121/", "/private/whl/cu121/", 60}, {"", "/private/simple/", 0}} {
		t.Run(fmt.Sprintf("%s-%d", tc.prefix, tc.age), func(t *testing.T) {
			const filename = "my_lib-1.0+cu121.whl"
			const ref = "../../archives/sub%2Fblob.whl?key=one%2Btwo&x=1"
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer internal" {
					t.Error("missing private origin credential")
				}
				switch r.URL.EscapedPath() {
				case tc.prefix:
					io.WriteString(w, `<a href="my-lib/">My_Lib</a>`)
				case tc.prefix + "my-lib/":
					http.Redirect(w, r, "/other/index/my-lib/", 302)
				case "/other/index/my-lib/":
					if tc.age != 0 {
						if r.Header.Get("Accept") != "application/vnd.pypi.simple.v1+json" {
							t.Error("missing PEP 691 negotiation")
						}
						fmt.Fprintf(w, `{"files":[{"filename":%q,"url":%q,"upload-time":"2000-01-01T00:00:00Z"}]}`, filename, ref)
					} else {
						fmt.Fprintf(w, `<a href="%s">%s</a>`, ref, filename)
					}
				case "/other/archives/sub%2Fblob.whl":
					if r.URL.RawQuery != "key=one%2Btwo&x=1" {
						t.Error("modified signed query")
					}
					io.WriteString(w, "wheel")
				default:
					t.Error("unexpected upstream path", r.URL.EscapedPath())
					w.WriteHeader(404)
				}
			}))
			defer origin.Close()
			repo := domain.Repository{ID: domain.NewRepoID(), Name: "python", Type: domain.RepoTypeProxy, Upstream: &domain.UpstreamConfig{URL: origin.URL + "/private", BearerToken: "internal"}}
			rt := &privateIndexRuntime{&ageRuntime{newMockRuntime(), core.ProxyPolicy{RemoteIndexPath: tc.setting, MinimumReleaseAgeMinutes: tc.age}}, core.NewKernel(core.KernelOptions{Store: indexRoutingStore{}})}
			defer rt.kernel.Shutdown(context.Background())
			d := New()
			root := ageRequest(d, rt, repo, "simple/")
			if root.Code != 200 || !strings.Contains(root.Body.String(), "my-lib/") {
				t.Fatal(root.Code, root.Body.String())
			}
			for _, p := range []string{"simple/My_Lib/", "packages/my-lib/upstream/" + filename} {
				w := ageRequest(d, rt, repo, p)
				if w.Code != 200 {
					t.Fatal(w.Code, w.Body.String())
				}
				if strings.HasPrefix(p, "simple/") {
					if strings.Contains(w.Body.String(), "key=") || !strings.Contains(w.Body.String(), "/packages/my-lib/upstream/"+filename) {
						t.Fatal(w.Body.String())
					}
				} else if w.Body.String() != "wheel" {
					t.Fatal(w.Body.String())
				}
			}
		})
	}
}
func TestRejectInvalidRemoteIndexPaths(t *testing.T) {
	for _, p := range []string{"https://other", "//other", "/a/../b", "/a/%2e/", "/x?token=secret", "/a\\b"} {
		if _, err := remoteIndexPath(p, "a"); err == nil {
			t.Errorf("accepted %q", p)
		}
	}
}
