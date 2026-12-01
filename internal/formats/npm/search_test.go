package npm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/protocol"
	"github.com/ccsert/arka/internal/spi"
)

type searchRouteStore struct {
	spi.Store
	repo, group domain.Repository
	grant       domain.Grant
	assets      map[string]domain.Asset
	paths       []string
}

func (s *searchRouteStore) GetRepositoryByName(_ context.Context, name string) (domain.Repository, error) {
	if name == s.group.Name {
		return s.group, nil
	}
	return s.repo, nil
}

func (s *searchRouteStore) GetRepository(_ context.Context, id domain.RepoID) (domain.Repository, error) {
	if id == s.group.ID {
		return s.group, nil
	}
	return s.repo, nil
}

func (s *searchRouteStore) GetUserRepoGrant(context.Context, domain.UserID, domain.RepoID) (domain.Grant, bool, error) {
	return s.grant, true, nil
}

func (s *searchRouteStore) ScanAssetsAfter(_ context.Context, _ domain.RepoID, prefix, after string, limit int) ([]domain.Asset, error) {
	var page []domain.Asset
	for _, path := range s.paths {
		if path > after && strings.HasPrefix(path, prefix) {
			page = append(page, s.assets[path])
			if len(page) == limit {
				break
			}
		}
	}
	return page, nil
}

func (s *searchRouteStore) GetAssetByPath(_ context.Context, _ domain.RepoID, path string) (domain.Asset, error) {
	if asset, ok := s.assets[path]; ok {
		return asset, nil
	}
	return domain.Asset{}, domain.NotFound("test asset missing")
}

type searchRouteBlobs struct {
	spi.BlobStore
	bodies map[string]string
	opens  []string
}

func (*searchRouteBlobs) Driver() string { return "search-test" }
func (b *searchRouteBlobs) Open(_ context.Context, key string) (io.ReadCloser, error) {
	b.opens = append(b.opens, key)
	if body, ok := b.bodies[key]; ok {
		return io.NopCloser(strings.NewReader(body)), nil
	}
	return nil, io.ErrClosedPipe
}

func TestScopedNpmSearchThroughProtocolRouter(t *testing.T) {
	repo := domain.Repository{ID: domain.NewRepoID(), PoolID: domain.NewPoolID(), Name: "npm-private", Format: "npm", Type: domain.RepoTypeHosted, Online: true}
	group := domain.Repository{ID: domain.NewRepoID(), Name: "npm-group", Format: "npm", Type: domain.RepoTypeGroup, Online: true, MemberIDs: []domain.RepoID{repo.ID}}
	selector := domain.NewSelectorID()
	store := &searchRouteStore{
		repo: repo, group: group, assets: make(map[string]domain.Asset),
		grant: domain.Grant{PathPrefix: "@team/", Permission: domain.PermRead, SelectorID: &selector,
			SelectorExpression: `path =~ "/@team/demo(/packument.json|/-/demo-(1.9.0|1.10.0).tgz)"`},
	}
	blobs := &searchRouteBlobs{bodies: make(map[string]string)}
	add := func(path, body string) {
		store.assets[path] = domain.Asset{RepoID: repo.ID, Path: path, StorageKey: path, SizeBytes: int64(len(body))}
		store.paths = append(store.paths, path)
		blobs.bodies[path] = body
	}
	for i := range 5001 {
		add(fmt.Sprintf("0earlier/-/x-%05d.tgz", i), "")
	}
	add("0outside/packument.json", `{"name":"outside","description":"permitted"}`)
	add("@team/blocked/packument.json", `{"name":"blocked","description":"permitted"}`)
	const packagePath = "@team/demo/packument.json"
	add(packagePath, `{
		"name":"@team/demo","dist-tags":{"latest":"3.0.0"},
		"versions":{
			"1.9.0":{"description":"older release"},
			"1.10.0":{"description":"permitted release"},
			"3.0.0":{"description":"secret release"}
		}
	}`)
	for _, v := range []string{"1.9.0", "1.10.0", "3.0.0"} {
		add("@team/demo/-/demo-"+v+".tgz", "archive")
	}
	slices.Sort(store.paths)
	i, _ := slices.BinarySearch(store.paths, packagePath)
	if i <= 5000 {
		t.Fatal("test package falls within the previous scan limit")
	}
	formats := spi.NewFormatRegistry()
	formats.MustRegister(New())
	kernel := core.NewKernel(core.KernelOptions{
		Store: store, Formats: formats, Auth: auth.NewService(store, "", 0), DefaultPoolID: repo.PoolID, DefaultBlobStore: blobs,
	})
	t.Cleanup(func() {
		if err := kernel.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	router := protocol.NewRouter(kernel, nil)
	ctx := auth.WithPrincipal(t.Context(), domain.Principal{UserID: domain.NewUserID(), Role: domain.RoleMember, Authenticated: true})
	search := func(repo, query string) npmSearchResponse {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodGet, "/repository/"+repo+"/-/v1/search?text="+query, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s search returned %d: %s", repo, w.Code, w.Body.String())
		}
		var result npmSearchResponse
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	for _, name := range []string{repo.Name, group.Name} {
		result := search(name, "permitted")
		if result.Total != 1 || len(result.Objects) != 1 {
			t.Fatalf("%s: wanted one authorized result, got %+v", name, result)
		}
		pkg := result.Objects[0].Package
		if pkg.Name != "@team/demo" || pkg.Version != "1.10.0" || pkg.Description != "permitted release" {
			t.Fatalf("%s: incorrect authorized summary: %+v", name, pkg)
		}
		if result := search(name, "secret"); result.Total != 0 {
			t.Fatalf("%s: unauthorized version matched search: %+v", name, result)
		}
	}
	for _, path := range blobs.opens {
		if path != packagePath {
			t.Fatalf("search opened unexpected blob %q", path)
		}
	}
}

type npmSearchFailureRuntime struct {
	*mockRuntime
	assetError      error
	cancel          context.CancelFunc
	cancelAfterWalk bool
	reads           int
}

func (r *npmSearchFailureRuntime) WalkRepositoryAssets(ctx context.Context, id domain.RepoID, prefix string, visit func(domain.Asset) error) error {
	if r.cancel != nil && !r.cancelAfterWalk {
		r.cancel()
	}
	err := r.mockRuntime.WalkRepositoryAssets(ctx, id, prefix, visit)
	if r.cancel != nil && r.cancelAfterWalk {
		r.cancel()
	}
	return err
}

func (r *npmSearchFailureRuntime) GetAsset(ctx context.Context, repo domain.Repository, path string) (domain.Asset, io.ReadCloser, error) {
	r.reads++
	if r.assetError != nil {
		return domain.Asset{}, nil, r.assetError
	}
	return r.mockRuntime.GetAsset(ctx, repo, path)
}

func TestNpmSearchPropagatesStorageErrorAndCancellation(t *testing.T) {
	for _, tc := range []struct {
		name          string
		assetError    error
		status        int
		cancel, after bool
		reads         int
	}{
		{name: "storage error", assetError: domain.StorageError("read package catalog", io.ErrClosedPipe), status: http.StatusServiceUnavailable, reads: 1},
		{name: "not found", assetError: domain.NotFound("packument disappeared"), status: http.StatusOK, reads: 1},
		{name: "forbidden", assetError: domain.Forbidden("packument access changed"), status: http.StatusOK, reads: 1},
		{name: "canceled before visiting", status: http.StatusInternalServerError, cancel: true},
		{name: "canceled before response", status: http.StatusInternalServerError, cancel: true, after: true, reads: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeHosted}
			rt := &npmSearchFailureRuntime{mockRuntime: newMockRuntime(), assetError: tc.assetError, cancelAfterWalk: tc.after}
			seedPackument(t, rt, repo, "pkg/packument.json", historicalPackument)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.cancel {
				rt.cancel = cancel
			}
			w := httptest.NewRecorder()
			r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/repository/npm/-/v1/search", nil)
			New().Serve(w, r, spi.ProtocolRequest{Repository: repo, RelPath: "-/v1/search"}, rt)
			if w.Code != tc.status || rt.reads != tc.reads {
				t.Fatalf("search returned %d: %s, reads %d", w.Code, w.Body.String(), rt.reads)
			}
		})
	}
}

type proxySearchAssetScope struct{}

type scopedProxySearchRuntime struct{ *ageRuntime }

func (r scopedProxySearchRuntime) ProtocolDiscoveryContext(ctx context.Context) context.Context {
	return ctx
}

func (r scopedProxySearchRuntime) ProtocolAssetContext(ctx context.Context, _ domain.Repository, path string) context.Context {
	return context.WithValue(ctx, proxySearchAssetScope{}, path)
}

func (r scopedProxySearchRuntime) Authorize(ctx context.Context, _ domain.Principal, _ domain.Repository, _ domain.Permission) error {
	if path, scoped := ctx.Value(proxySearchAssetScope{}).(string); scoped && (path == "" || path == "pkg/-/pkg-3.0.0.tgz") {
		return domain.Forbidden("path outside the search grant")
	}
	return nil
}

func TestNpmSearchUsesActiveReleaseEvidence(t *testing.T) {
	rt := scopedProxySearchRuntime{&ageRuntime{newMockRuntime(), core.ProxyPolicy{MinimumReleaseAgeMinutes: 120}}}
	repo := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeProxy, Name: "proxy",
		Upstream: &domain.UpstreamConfig{URL: "https://new-registry.example"}}
	previous := repo
	previous.Upstream = &domain.UpstreamConfig{URL: "https://old-registry.example"}
	const plain = "pkg/packument.json"
	seedPackument(t, rt, repo, plain, `{"name":"pkg","versions":{"8.0.0":{}},"time":{"8.0.0":"2000-01-01T00:00:00Z"}}`)
	seedPackument(t, rt, repo, packumentKey(rt, previous, "pkg"), `{"name":"pkg","versions":{"9.0.0":{}},"time":{"9.0.0":"2000-01-01T00:00:00Z"}}`)
	raw := fmt.Sprintf(`{"name":"pkg","versions":{"1.0.0":{},"2.0.0":{},"3.0.0":{}},"dist-tags":{"latest":"2.0.0"},"time":{"1.0.0":"2000-01-01T00:00:00Z","2.0.0":%q,"3.0.0":"2000-01-01T00:00:00Z"}}`,
		time.Now().UTC().Format(time.RFC3339))
	seedPackument(t, rt, repo, packumentKey(rt, repo, "pkg"), raw)
	seedPackument(t, rt, repo, packumentKey(rt, repo, "evidence-only"),
		`{"name":"evidence-only","versions":{"1.0.0":{}},"time":{"1.0.0":"2000-01-01T00:00:00Z"}}`)

	w := npmRequest(New(), rt, repo, http.MethodGet, "-/v1/search", "", "")
	if w.Code != http.StatusOK {
		t.Fatalf("search returned %d: %s", w.Code, w.Body.String())
	}
	var result npmSearchResponse
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Total != 2 || len(result.Objects) != 2 ||
		result.Objects[0].Package.Name != "evidence-only" ||
		result.Objects[1].Package.Name != "pkg" || result.Objects[1].Package.Version != "1.0.0" {
		t.Fatalf("search did not use the current origin's mature releases exactly once: %s", w.Body.String())
	}
}

func TestNpmSearchRejectsMalformedVersionManifest(t *testing.T) {
	for _, manifest := range []string{"null", `"not-an-object"`} {
		t.Run(manifest, func(t *testing.T) {
			base := &ageRuntime{mockRuntime: newMockRuntime()}
			repo := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeProxy}
			seedPackument(t, base, repo, "pkg/packument.json", `{"versions":{"1.0.0":`+manifest+`}}`)
			d := New()
			for _, rt := range []spi.Runtime{base, scopedProxySearchRuntime{base}} {
				for _, rel := range []string{"-/v1/search", "pkg"} {
					w := npmRequest(d, rt, repo, http.MethodGet, rel, "", "")
					if w.Code != http.StatusInternalServerError {
						t.Fatalf("%T route %s returned %d: %s", rt, rel, w.Code, w.Body.String())
					}
				}
			}
		})
	}
}

type routedSearchStore struct {
	*searchRouteStore
	rule domain.RoutingRule
}

func (s routedSearchStore) RoutingBinding(context.Context, domain.RepoID) (*domain.RoutingRuleID, int64, error) {
	return &s.rule.ID, 1, nil
}

func (s routedSearchStore) ListRoutingRules(context.Context) ([]domain.RoutingRule, error) {
	return []domain.RoutingRule{s.rule}, nil
}

func TestNpmProxySearchAppliesRoutingRulesToRepositoryReaders(t *testing.T) {
	rule := domain.RoutingRule{ID: domain.NewRoutingRuleID(), Name: "deny-versions", Mode: "block",
		Matchers: []string{`/demo/-/demo-2\.0\.0\.tgz`, `/hidden/-/hidden-1\.0\.0\.tgz`, `/demo/-/demo-1\.0\.0\.tgz\?denied=1`, `/private`}}
	repo := domain.Repository{ID: domain.NewRepoID(), PoolID: domain.NewPoolID(), Name: "npm-proxy", Format: "npm",
		Type: domain.RepoTypeProxy, Online: true, Upstream: &domain.UpstreamConfig{URL: "https://registry.example"},
		ProxyPolicy: domain.ProxyPolicy{MinimumReleaseAgeMinutes: 60}, RoutingRuleID: &rule.ID}
	bodies := map[string]string{
		core.ReleaseEvidencePath(repo, "demo/packument.json"): `{
			"name":"demo","description":"blocked release description","dist-tags":{"latest":"2.0.0"},
			"versions":{"1.0.0":{"description":"visible release"},"2.0.0":{"description":"blocked release"}},
			"time":{"1.0.0":"2000-01-01T00:00:00Z","2.0.0":"2000-01-01T00:00:00Z"}
		}`,
		core.ReleaseEvidencePath(repo, "hidden/packument.json"): `{
			"name":"hidden","dist-tags":{"latest":"1.0.0"},"versions":{"1.0.0":{"description":"demo hidden release"}},
			"time":{"1.0.0":"2000-01-01T00:00:00Z"}
		}`,
		core.ReleaseEvidencePath(repo, "public/packument.json"): `{
			"name":"public","description":"public package description","dist-tags":{"latest":"1.0.0"},
			"versions":{"1.0.0":{}},"time":{"1.0.0":"2000-01-01T00:00:00Z"}
		}`,
		core.ReleaseEvidencePath(repo, "private/packument.json"): `{
			"name":"private","dist-tags":{"latest":"1.0.0"},"versions":{"1.0.0":{"description":"demo private release"}},
			"time":{"1.0.0":"2000-01-01T00:00:00Z"}
		}`,
		"demo/-/demo-2.0.0.tgz": "cached archive",
	}
	fixture := &searchRouteStore{repo: repo, grant: domain.Grant{Permission: domain.PermRead}, assets: make(map[string]domain.Asset)}
	for path, body := range bodies {
		fixture.assets[path] = domain.Asset{RepoID: repo.ID, Path: path, StorageKey: path, SizeBytes: int64(len(body))}
		fixture.paths = append(fixture.paths, path)
	}
	slices.Sort(fixture.paths)
	store := routedSearchStore{fixture, rule}
	formats := spi.NewFormatRegistry()
	formats.MustRegister(New())
	kernel := core.NewKernel(core.KernelOptions{
		Store: store, Formats: formats, Auth: auth.NewService(store, "", 0), DefaultPoolID: repo.PoolID,
		DefaultBlobStore: &searchRouteBlobs{bodies: bodies},
	})
	kernel.ConfigureEgress(func(repo domain.Repository) core.ProxyPolicy { return core.ProxyPolicy(repo.ProxyPolicy) }, nil)
	t.Cleanup(func() {
		if err := kernel.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})

	router := protocol.NewRouter(kernel, nil)
	principal := domain.Principal{UserID: domain.NewUserID(), Role: domain.RoleMember, Authenticated: true}
	ctx := auth.WithPrincipal(t.Context(), principal)
	req := spi.ProtocolRequest{Repository: repo, Principal: principal}
	members, err := spi.MetadataMembers(ctx, kernel, req)
	if err != nil || len(members) != 1 || !members[0].Full {
		t.Fatalf("expected a full repository reader, got %+v (%v)", members, err)
	}
	searchCtx := core.WithRoutingQuery(ctx, "text=demo")
	if visible, err := members[0].ProxyEntryVisible(searchCtx, kernel, "demo/-/demo-2.0.0.tgz"); visible || err != nil {
		t.Fatalf("derived tarball check ignored the routing rule: visible=%t, err=%v", visible, err)
	}

	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/repository/"+repo.Name+"/"+path, nil)
		// Match the production HTTP middleware's request routing context.
		router.ServeHTTP(w, r.WithContext(core.WithRoutingQuery(r.Context(), r.URL.RawQuery)))
		return w
	}
	for _, path := range []string{"demo/-/demo-2.0.0.tgz", "demo/-/demo-1.0.0.tgz?denied=1"} {
		if w := get(path); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), rule.Name) {
			t.Fatalf("download %s returned %d: %s", path, w.Code, w.Body.String())
		}
	}
	search := func(query string) npmSearchResponse {
		t.Helper()
		w := get("-/v1/search" + query)
		var result npmSearchResponse
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatalf("search %q returned %d: %s", query, w.Code, w.Body.String())
		}
		return result
	}
	for _, query := range []string{"", "?text=demo"} {
		want := 2
		if query != "" {
			want = 1
		}
		result := search(query)
		if result.Total != want || len(result.Objects) != want ||
			result.Objects[0].Package.Name != "demo" || result.Objects[0].Package.Version != "1.0.0" ||
			result.Objects[0].Package.Description != "visible release" {
			t.Fatalf("search %q did not apply route visibility to every release: %+v", query, result)
		}
		if want == 2 && (result.Objects[1].Package.Name != "public" || result.Objects[1].Package.Description != "public package description") {
			t.Fatalf("search %q did not retain visible package metadata: %+v", query, result)
		}
	}
	for _, query := range []string{"?text=hidden", "?text=private"} {
		if result := search(query); result.Total != 0 || len(result.Objects) != 0 {
			t.Fatalf("search %q advertised a blocked package: %+v", query, result)
		}
	}
}
