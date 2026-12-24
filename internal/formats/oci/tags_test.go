package oci

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type listingAssetContextKey struct{}

type listingRuntime struct {
	*mockRuntime
	assets map[domain.RepoID][]domain.Asset
	denied map[string]bool
	pages  int
}

func (rt *listingRuntime) WalkRepositoryAssets(_ context.Context, repoID domain.RepoID, prefix string, visit func(domain.Asset) error) error {
	assets := rt.assets[repoID]
	for start := 0; start < len(assets); start += 200 {
		rt.pages++
		for _, asset := range assets[start:min(start+200, len(assets))] {
			if strings.HasPrefix(asset.Path, prefix) {
				if err := visit(asset); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (*listingRuntime) ProtocolAssetContext(ctx context.Context, _ domain.Repository, path string) context.Context {
	return context.WithValue(ctx, listingAssetContextKey{}, path)
}

func (rt *listingRuntime) ProtocolDiscoveryContext(ctx context.Context) context.Context {
	return rt.ProtocolAssetContext(ctx, domain.Repository{}, "")
}

func (rt *listingRuntime) Authorize(ctx context.Context, _ domain.Principal, _ domain.Repository, _ domain.Permission) error {
	path, _ := ctx.Value(listingAssetContextKey{}).(string)
	if rt.denied[path] {
		return domain.Forbidden("asset hidden by selector")
	}
	return nil
}

func TestOCIListingsPageCompleteAuthorizedView(t *testing.T) {
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "hosted", Type: domain.RepoTypeHosted}
	group := domain.Repository{ID: domain.NewRepoID(), Name: "group", Type: domain.RepoTypeGroup}
	rt := &listingRuntime{
		mockRuntime: newMockRuntime(),
		assets:      make(map[domain.RepoID][]domain.Asset),
		denied:      make(map[string]bool),
	}
	rt.groupMap[group.ID] = []domain.Repository{repo}
	insert := func(path string, denied bool) {
		rt.assets[repo.ID] = append(rt.assets[repo.ID], domain.Asset{Path: path, RepoID: repo.ID})
		rt.denied[path] = denied
	}
	for i := 0; i < 10001; i++ {
		insert(fmt.Sprintf("manifests/tags/team/app/a%05d", i), true)
	}
	insert("manifests/tags/team/app/last-a", false)
	insert("manifests/tags/team/app/last-b", true)
	insert("manifests/tags/team/app/last-c", false)
	insert("manifests/tags/team/hidden/latest", true)
	insert("manifests/tags/team/late/latest", false)
	insert(publishedManifestDigestPath("z/only-digest", strings.Repeat("a", 64)), false)

	d := New()
	for _, tc := range []struct {
		target, field, first, second, last string
	}{
		{"team/app/tags/list", "tags", "last-a", "last-c", ""},
		{"_catalog", "repositories", "team/app", "team/late", "z/only-digest"},
	} {
		t.Run(tc.field, func(t *testing.T) {
			read := func(target string, want []string) string {
				t.Helper()
				w := serveTestV2(d, rt, group, http.MethodGet, target, nil)
				var result map[string]json.RawMessage
				var got []string
				if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil || json.Unmarshal(result[tc.field], &got) != nil || !reflect.DeepEqual(got, want) {
					t.Fatalf("GET %s: status %d, got %q, want %q (%s)", target, w.Code, got, want, w.Body)
				}
				return w.Header().Get("Link")
			}
			link := read(tc.target+"?n=1", []string{tc.first})
			wantLink := "</v2/group/" + tc.target + "?last=" + strings.ReplaceAll(tc.first, "/", "%2F") + "&n=1>; rel=\"next\""
			if link != wantLink {
				t.Fatalf("Link %q, want %q", link, wantLink)
			}
			next, _, _ := strings.Cut(strings.TrimPrefix(link, "</v2/group/"), ">")
			link = read(next, []string{tc.second})
			if tc.last != "" {
				next, _, _ = strings.Cut(strings.TrimPrefix(link, "</v2/group/"), ">")
				link = read(next, []string{tc.last})
			}
			if link != "" {
				t.Fatalf("unexpected final Link %q", link)
			}
			if link := read(tc.target+"?n=0", []string{}); link != "" {
				t.Fatalf("zero-sized page returned a Link %q", link)
			}
			want := []string{tc.second}
			if tc.last != "" {
				want = append(want, tc.last)
			}
			read(tc.target+"?last="+tc.first, want)
			if w := serveTestV2(d, rt, group, http.MethodGet, tc.target+"?n=-1", nil); w.Code != http.StatusBadRequest {
				t.Fatalf("invalid n: %d %s", w.Code, w.Body)
			}
		})
	}
	// The same inventory without selector filtering also crosses the old limit.
	rt.denied = nil
	w := serveTestV2(d, rt, repo, http.MethodGet, "team/app/tags/list", nil)
	var full struct {
		Tags []string `json:"tags"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &full); w.Code != http.StatusOK || err != nil || len(full.Tags) != 10004 || full.Tags[10003] != "last-c" {
		t.Fatalf("unrestricted full listing: status %d, count %d, error %v", w.Code, len(full.Tags), err)
	}
	if rt.pages < 51 {
		t.Fatalf("inventory pages visited: %d", rt.pages)
	}
}

func TestOCIProxyTagsFollowsUpstreamContinuationBeforeFiltering(t *testing.T) {
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "proxy", Type: domain.RepoTypeProxy}
	rt := &listingRuntime{mockRuntime: newMockRuntime(), denied: map[string]bool{"manifests/tags/team/app/hidden": true}}
	const endpoint = "v2/team/app/tags/list"
	page := func(tags, link string) func() (*spi.UpstreamResponse, error) {
		return func() (*spi.UpstreamResponse, error) {
			return &spi.UpstreamResponse{
				StatusCode: http.StatusOK, URL: "https://upstream.invalid/base/" + endpoint,
				Header: http.Header{"Link": {link}}, Body: io.NopCloser(strings.NewReader(tags)),
			}, nil
		}
	}
	rt.upstream[endpoint+"?n=1000"] = page(`{"tags":["first","hidden"]}`, `<?cursor=continue>; rel="next"`)
	rt.upstream[endpoint+"?cursor=continue"] = page(`{"tags":["later","first"]}`, "")
	d := New()
	w := serveTestV2(d, rt, repo, http.MethodGet, "team/app/tags/list?n=1&last=first", nil)
	if w.Code != http.StatusOK || w.Body.String() != `{"name":"team/app","tags":["later"]}` || w.Header().Get("Link") != "" {
		t.Fatalf("paged Proxy tags: %d %s, link %q", w.Code, w.Body, w.Header().Get("Link"))
	}
	rt.upstream[endpoint+"?cursor=continue"] = page(`{"tags":["later"]}`, `<https://elsewhere.invalid/v2/tags/list?n=1>; rel="next"`)
	w = serveTestV2(d, rt, repo, http.MethodGet, "team/app/tags/list", nil)
	if w.Code != http.StatusBadGateway {
		t.Fatalf("invalid Proxy continuation: %d %s", w.Code, w.Body)
	}
}

func TestOCIProxyTagsPaginatesLegacyUpstreamWithoutLink(t *testing.T) {
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "proxy", Type: domain.RepoTypeProxy}
	rt := newMockRuntime()
	tags := make([]string, upstreamTagPageSize)
	for i := range tags {
		tags[i] = fmt.Sprintf("tag-%04d", i)
	}
	register := func(query string, values []string) {
		t.Helper()
		raw, err := json.Marshal(struct {
			Tags []string `json:"tags"`
		}{values})
		if err != nil {
			t.Fatal(err)
		}
		rt.upstream["v2/team/app/tags/list?"+query] = func() (*spi.UpstreamResponse, error) {
			return &spi.UpstreamResponse{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
		}
	}
	register("n=1000", tags)
	register("n=1000&last=tag-0999", []string{"tag-1000"})
	w := serveTestV2(New(), rt, repo, http.MethodGet, "team/app/tags/list?last=tag-0999", nil)
	if w.Code != http.StatusOK || w.Body.String() != `{"name":"team/app","tags":["tag-1000"]}` {
		t.Fatalf("legacy Proxy pagination: %d %s", w.Code, w.Body)
	}
}

func TestOCITagPaginationUsesCaseFoldedOrdering(t *testing.T) {
	rt := newMockRuntime()
	d := New()
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "hosted", Type: domain.RepoTypeHosted}
	for _, tag := range []string{"z", "B", "a", "A", "aZ", "Az", "b"} {
		w := serveTestV2(d, rt, repo, http.MethodPut, "team/app/manifests/"+tag, strings.NewReader(`{"schemaVersion":2}`))
		if w.Code != http.StatusCreated {
			t.Fatalf("PUT %s: %d %s", tag, w.Code, w.Body)
		}
	}
	target := "team/app/tags/list?n=1"
	for _, want := range []string{"A", "a", "Az", "aZ", "B", "b", "z"} {
		w := serveTestV2(d, rt, repo, http.MethodGet, target, nil)
		if w.Code != http.StatusOK || w.Body.String() != fmt.Sprintf(`{"name":"team/app","tags":[%q]}`, want) {
			t.Fatalf("page for %q: %d %s", want, w.Code, w.Body)
		}
		link := w.Header().Get("Link")
		if want == "z" {
			if link != "" {
				t.Fatalf("final Link %q", link)
			}
			break
		}
		var ok bool
		target, _, ok = strings.Cut(strings.TrimPrefix(link, "</v2/hosted/"), ">")
		if !ok || !strings.Contains(target, "last="+want+"&") {
			t.Fatalf("invalid cursor after %q: %q", want, link)
		}
	}
}

type selectorListingRuntime struct {
	*mockRuntime
	deniedAncestor domain.RepoID
}

func (*selectorListingRuntime) ProtocolAssetContext(ctx context.Context, _ domain.Repository, asset string) context.Context {
	return context.WithValue(ctx, listingAssetContextKey{}, asset)
}

func (*selectorListingRuntime) ProtocolDiscoveryContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, listingAssetContextKey{}, "")
}

func (rt *selectorListingRuntime) Authorize(ctx context.Context, _ domain.Principal, repo domain.Repository, _ domain.Permission) error {
	asset, _ := ctx.Value(listingAssetContextKey{}).(string)
	if asset == "" {
		return nil
	}
	if !strings.HasPrefix(asset, "manifests/tags/team/app/visible") {
		return domain.Forbidden("selector only authorizes manifest storage paths")
	}
	if strings.HasSuffix(asset, "/visible-blocked") {
		for _, ancestor := range repo.GroupAncestors {
			if ancestor.ID == rt.deniedAncestor {
				return domain.Forbidden("ancestor denies this tag")
			}
		}
	}
	return nil
}

func (rt *selectorListingRuntime) ResolveGroupMembers(ctx context.Context, group domain.Repository, actor domain.Principal) ([]domain.Repository, error) {
	if err := rt.Authorize(ctx, actor, group, domain.PermRead); err != nil {
		return nil, err
	}
	return rt.mockRuntime.ResolveGroupMembers(ctx, group, actor)
}

func TestGroupTagsUsesDiscoveryAndFiltersConcretePathsThroughAncestors(t *testing.T) {
	d := New()
	rt := &selectorListingRuntime{mockRuntime: newMockRuntime(), deniedAncestor: domain.NewRepoID()}
	group := domain.Repository{ID: domain.NewRepoID(), Name: "group", Type: domain.RepoTypeGroup}
	leaf := domain.Repository{ID: domain.NewRepoID(), Name: "leaf", Type: domain.RepoTypeHosted, GroupAncestors: []domain.Repository{group, {ID: rt.deniedAncestor}}}
	rt.groupMap[group.ID] = []domain.Repository{leaf}
	for _, tag := range []string{"visible", "visible-blocked", "hidden"} {
		if _, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{Repository: leaf, RelPath: tagManifestPrefix + "team/app/" + tag, Body: strings.NewReader(`{"schemaVersion":2}`)}); err != nil {
			t.Fatal(err)
		}
	}
	for path, want := range map[string]string{"team/app/tags/list": `{"name":"team/app","tags":["visible"]}`, "team/app/manifests/visible": `{"schemaVersion":2}`} {
		req := httptest.NewRequest(http.MethodGet, "/v2/group/"+path, nil)
		req = req.WithContext(context.WithValue(req.Context(), listingAssetContextKey{}, path))
		w := httptest.NewRecorder()
		d.ServeV2(w, req, spi.ProtocolRequest{Repository: group, RelPath: path, Principal: domain.Principal{Authenticated: true}}, false, rt)
		if w.Code != http.StatusOK || w.Body.String() != want {
			t.Errorf("GET %s: %d %s", path, w.Code, w.Body)
		}
	}
}

func TestProxyTagsRejectsStalledOrUnboundedTraversal(t *testing.T) {
	const endpoint = "v2/team/app/tags/list"
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "proxy", Type: domain.RepoTypeProxy}
	for _, tc := range []struct {
		name       string
		secondTags string
		link       string
		wantError  string
	}{
		{"same items with new cursor", `["a"]`, `<?cursor=2>; rel="next"`, "no new tags"},
		{"same cursor with new items", `["b"]`, `<?cursor=1>; rel="next"`, "repeated a cursor"},
		{"last rewinds despite new items", `["b"]`, `<?last=a>; rel="next"`, "did not advance last"},
		{"empty page with next link", `[]`, `<?cursor=2>; rel="next"`, "no new tags"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := newMockRuntime()
			rt.upstream[endpoint+"?n=1000"] = upstreamTagsFixture(`["a"]`, `<?cursor=1>; rel="next"`)
			rt.upstream[endpoint+"?cursor=1"] = upstreamTagsFixture(tc.secondTags, tc.link)
			w := serveTestV2(New(), rt, repo, http.MethodGet, "team/app/tags/list", nil)
			if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), tc.wantError) || strings.Contains(w.Body.String(), `"tags":`) {
				t.Fatalf("stalled upstream: %d %s", w.Code, w.Body)
			}
		})
	}
	rt := newMockRuntime()
	rt.upstream[endpoint+"?n=1000"] = upstreamTagsFixture(`["a"]`, `<?cursor=1>; rel="next"`)
	budget := &upstreamTagBudget{ctx: t.Context(), pages: 1}
	err := collectUpstreamTags(budget, rt, repo, "team/app", func(string) error { return nil })
	if !domain.IsCode(err, domain.ErrCodeUpstreamError) || !strings.Contains(err.Error(), "page budget") {
		t.Fatalf("page budget: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	budget = &upstreamTagBudget{ctx: ctx, pages: 5}
	err = collectUpstreamTags(budget, rt, repo, "team/app", func(string) error { t.Fatal("canceled traversal visited a tag"); return nil })
	if !errors.Is(err, context.Canceled) || !domain.IsCode(err, domain.ErrCodeUpstreamError) {
		t.Fatalf("canceled traversal: %v", err)
	}
	timedOut, stop := context.WithTimeout(t.Context(), 0)
	defer stop()
	err = collectUpstreamTags(&upstreamTagBudget{ctx: timedOut, pages: 5}, rt, repo, "team/app", func(string) error {
		t.Fatal("expired traversal visited a tag")
		return nil
	})
	if !errors.Is(err, context.DeadlineExceeded) || !domain.IsCode(err, domain.ErrCodeUpstreamError) {
		t.Fatalf("expired traversal: %v", err)
	}
}

func upstreamTagsFixture(tags, link string) func() (*spi.UpstreamResponse, error) {
	return func() (*spi.UpstreamResponse, error) {
		return &spi.UpstreamResponse{
			StatusCode: http.StatusOK, URL: "https://upstream.invalid/v2/team/app/tags/list",
			Header: http.Header{"Link": {link}}, Body: io.NopCloser(strings.NewReader(`{"tags":` + tags + `}`)),
		}, nil
	}
}

func TestOCISearchBeforePaginationAndKeepsAuthorization(t *testing.T) {
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "hosted", Type: domain.RepoTypeHosted}
	rt := &listingRuntime{
		mockRuntime: newMockRuntime(),
		assets:      make(map[domain.RepoID][]domain.Asset),
		denied:      make(map[string]bool),
	}
	add := func(path string, denied bool) {
		rt.assets[repo.ID] = append(rt.assets[repo.ID], domain.Asset{Path: path, RepoID: repo.ID})
		rt.denied[path] = denied
	}
	for n := 0; n < 220; n++ {
		add(fmt.Sprintf("manifests/tags/a/tool-%03d/10-%03d", n, n), false)
	}
	add("manifests/tags/team/late/service/latest", false)
	add("manifests/tags/team/late/service/latest-edge", false)
	add("manifests/tags/team/late/service/prelatest", false)
	add("manifests/tags/team/late/service/latest-secret", true)
	add("manifests/tags/team/late/worker/one", false)
	add("manifests/tags/team/late/admin/private", true)

	d := New()
	catalog := serveTestV2(d, rt, repo, http.MethodGet, "_catalog?q=TEAM%2Flate&n=1", nil)
	if catalog.Code != http.StatusOK || catalog.Body.String() != `{"repositories":["team/late/service"]}` ||
		!strings.Contains(catalog.Header().Get("Link"), "q=TEAM%2Flate") ||
		!strings.Contains(catalog.Header().Get("Link"), "last=team%2Flate%2Fservice") {
		t.Fatalf("filtered catalog/cursor: %d %s %s", catalog.Code, catalog.Body.String(), catalog.Header().Get("Link"))
	}
	next := serveTestV2(d, rt, repo, http.MethodGet, "_catalog?q=TEAM%2Flate&n=1&last=team%2Flate%2Fservice", nil)
	if next.Code != http.StatusOK || next.Body.String() != `{"repositories":["team/late/worker"]}` || next.Header().Get("Link") != "" {
		t.Fatalf("catalog second page: %d %s", next.Code, next.Body.String())
	}
	tags := serveTestV2(d, rt, repo, http.MethodGet, "team/late/service/tags/list?q=latest", nil)
	if tags.Code != http.StatusOK || tags.Body.String() != `{"name":"team/late/service","tags":["latest","latest-edge"]}` {
		t.Fatalf("filtered tags: %d %s", tags.Code, tags.Body.String())
	}
	for _, path := range []string{"_catalog?q=a&q=b", "_catalog?q=" + strings.Repeat("a", 256), "_catalog?q=late&n=1001"} {
		if w := serveTestV2(d, rt, repo, http.MethodGet, path, nil); w.Code != http.StatusBadRequest {
			t.Errorf("expected invalid search request, got %d", w.Code)
		}
	}
}

func TestOCIVersionOrderedTagsShareCursorWithSearch(t *testing.T) {
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "hosted", Type: domain.RepoTypeHosted}
	rt := &listingRuntime{mockRuntime: newMockRuntime(), assets: make(map[domain.RepoID][]domain.Asset), denied: make(map[string]bool)}
	for _, label := range []string{"2.19.9", "2.19.10", "2.19.10-rc.10", "2.19.10-rc.2", "2.19.9-rc.99", "latest", "develop", "v2.19.10", "2.20", "9.0.0"} {
		path := "manifests/tags/team/app/" + label
		rt.assets[repo.ID] = append(rt.assets[repo.ID], domain.Asset{Path: path, RepoID: repo.ID})
		rt.denied[path] = label == "9.0.0"
	}
	d := New()
	fetch := func(path string) ([]string, string) {
		t.Helper()
		w := serveTestV2(d, rt, repo, http.MethodGet, path, nil)
		var page struct{ Tags []string }
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &page) != nil {
			t.Fatalf("tag listing: %d %s", w.Code, w.Body.String())
		}
		return page.Tags, w.Header().Get("Link")
	}
	first, link := fetch("team/app/tags/list?order=version-desc&n=4")
	if !reflect.DeepEqual(first, []string{"latest", "2.20", "2.19.10", "v2.19.10"}) ||
		!strings.Contains(link, "order=version-desc") || !strings.Contains(link, "last=v2.19.10") {
		t.Fatalf("first ordered page: %v; link: %s", first, link)
	}
	second, _ := fetch("team/app/tags/list?order=version-desc&n=4&last=v2.19.10")
	if !reflect.DeepEqual(second, []string{"2.19.10-rc.10", "2.19.10-rc.2", "2.19.9", "2.19.9-rc.99"}) {
		t.Fatalf("later ordered page: %v", second)
	}
	filtered, link := fetch("team/app/tags/list?order=version-desc&q=2.19&n=1")
	if !reflect.DeepEqual(filtered, []string{"2.19.10"}) || !strings.Contains(link, "q=2.19") {
		t.Fatalf("ordered search: %v; link: %s", filtered, link)
	}
	ascending, _ := fetch("team/app/tags/list?n=1")
	if !reflect.DeepEqual(ascending, []string{"2.19.10"}) {
		t.Fatalf("conventional client ordering changed: %v", ascending)
	}
}

type perRepoUpstreamRuntime struct {
	*mockRuntime
	byRepo map[domain.RepoID]func(ctx context.Context, relPath string) (*spi.UpstreamResponse, error)
	calls  atomic.Int32
}

func (rt *perRepoUpstreamRuntime) FetchUpstream(ctx context.Context, repo domain.Repository, relPath string) (*spi.UpstreamResponse, error) {
	rt.calls.Add(1)
	if fn, ok := rt.byRepo[repo.ID]; ok {
		return fn(ctx, relPath)
	}
	return &spi.UpstreamResponse{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(""))}, nil
}

func TestOCIImagesViewTagsSkipsUpstreamProxyDiscovery(t *testing.T) {
	d := New()
	hosted := domain.Repository{ID: domain.NewRepoID(), Name: "docker-hosted", Type: domain.RepoTypeHosted}
	proxy := domain.Repository{ID: domain.NewRepoID(), Name: "gcr-io-proxy", Type: domain.RepoTypeProxy}
	group := domain.Repository{ID: domain.NewRepoID(), Name: "docker-group", Type: domain.RepoTypeGroup}

	rt := &perRepoUpstreamRuntime{
		mockRuntime: newMockRuntime(),
		byRepo: map[domain.RepoID]func(context.Context, string) (*spi.UpstreamResponse, error){
			proxy.ID: func(_ context.Context, _ string) (*spi.UpstreamResponse, error) {
				return nil, domain.UpstreamError("upstream should not be queried for view=images", errors.New("timeout"))
			},
		},
	}
	rt.groupMap[group.ID] = []domain.Repository{hosted, proxy}
	if _, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{
		Repository: hosted, RelPath: tagManifestPrefix + "team/app/v1.0.0", Body: strings.NewReader(`{"schemaVersion":2}`),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{
		Repository: proxy, RelPath: tagManifestPrefix + "team/app/v0.9.0", Body: strings.NewReader(`{"schemaVersion":2}`),
	}); err != nil {
		t.Fatal(err)
	}

	w := serveTestV2(d, rt, group, http.MethodGet, "team/app/tags/list?n=50&view=images&order=version-desc", nil)
	if w.Code != http.StatusOK || w.Body.String() != `{"name":"team/app","tags":["v1.0.0","v0.9.0"]}` {
		t.Fatalf("group view=images tags: %d %s", w.Code, w.Body.String())
	}
	if got := rt.calls.Load(); got != 0 {
		t.Fatalf("group view=images made %d upstream calls, want 0", got)
	}

	w = serveTestV2(d, rt, proxy, http.MethodGet, "team/app/tags/list?n=50&view=images&order=version-desc", nil)
	if w.Code != http.StatusOK || w.Body.String() != `{"name":"team/app","tags":["v0.9.0"]}` {
		t.Fatalf("proxy view=images tags: %d %s", w.Code, w.Body.String())
	}
	if got := rt.calls.Load(); got != 0 {
		t.Fatalf("proxy view=images made %d upstream calls, want 0", got)
	}
}

func TestOCIGroupTagsIsolatesFailingProxiesAndPreservesHealthyMembers(t *testing.T) {
	d := New()
	hosted := domain.Repository{ID: domain.NewRepoID(), Name: "docker-hosted", Type: domain.RepoTypeHosted}
	healthyProxy := domain.Repository{ID: domain.NewRepoID(), Name: "quay-proxy", Type: domain.RepoTypeProxy}
	brokenProxy := domain.Repository{ID: domain.NewRepoID(), Name: "gcr-proxy", Type: domain.RepoTypeProxy}
	group := domain.Repository{ID: domain.NewRepoID(), Name: "docker-group", Type: domain.RepoTypeGroup}

	var mu sync.Mutex
	inFlight := 0
	maxInFlight := 0

	rt := &perRepoUpstreamRuntime{
		mockRuntime: newMockRuntime(),
		byRepo: map[domain.RepoID]func(context.Context, string) (*spi.UpstreamResponse, error){
			healthyProxy.ID: func(_ context.Context, _ string) (*spi.UpstreamResponse, error) {
				mu.Lock()
				inFlight++
				if inFlight > maxInFlight {
					maxInFlight = inFlight
				}
				mu.Unlock()
				time.Sleep(40 * time.Millisecond)
				mu.Lock()
				inFlight--
				mu.Unlock()
				return &spi.UpstreamResponse{
					StatusCode: http.StatusOK,
					URL:        "https://quay.invalid/v2/team/app/tags/list",
					Body:       io.NopCloser(strings.NewReader(`{"tags":["proxy-ok"]}`)),
				}, nil
			},
			brokenProxy.ID: func(_ context.Context, _ string) (*spi.UpstreamResponse, error) {
				mu.Lock()
				inFlight++
				if inFlight > maxInFlight {
					maxInFlight = inFlight
				}
				mu.Unlock()
				time.Sleep(40 * time.Millisecond)
				mu.Lock()
				inFlight--
				mu.Unlock()
				return nil, domain.UpstreamError("dial tcp timeout", context.DeadlineExceeded)
			},
		},
	}
	rt.groupMap[group.ID] = []domain.Repository{hosted, brokenProxy, healthyProxy}
	if _, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{
		Repository: hosted, RelPath: tagManifestPrefix + "team/app/local-tag", Body: strings.NewReader(`{"schemaVersion":2}`),
	}); err != nil {
		t.Fatal(err)
	}

	w := serveTestV2(d, rt, group, http.MethodGet, "team/app/tags/list", nil)
	if w.Code != http.StatusOK || w.Body.String() != `{"name":"team/app","tags":["local-tag","proxy-ok"]}` {
		t.Fatalf("group tags with one broken proxy: %d %s", w.Code, w.Body.String())
	}
	if maxInFlight < 2 {
		t.Fatalf("expected concurrent group proxy upstream fan-out, maxInFlight=%d", maxInFlight)
	}

	// A proxy-only group where every member fails and no cached tags exist must still fail closed with 502.
	allBrokenGroup := domain.Repository{ID: domain.NewRepoID(), Name: "broken-group", Type: domain.RepoTypeGroup}
	rt.groupMap[allBrokenGroup.ID] = []domain.Repository{brokenProxy}
	w = serveTestV2(d, rt, allBrokenGroup, http.MethodGet, "team/app/tags/list", nil)
	if w.Code != http.StatusBadGateway {
		t.Fatalf("all-broken proxy group: got %d %s, want 502", w.Code, w.Body.String())
	}
}

type batchCatalogRuntime struct {
	*listingRuntime
	artifacts           map[domain.ArtifactID]domain.Artifact
	authorizeCalls      int
	singleArtifactCalls int
	batchArtifactCalls  int
}

func (rt *batchCatalogRuntime) Authorize(ctx context.Context, p domain.Principal, repo domain.Repository, perm domain.Permission) error {
	rt.authorizeCalls++
	return rt.listingRuntime.Authorize(ctx, p, repo, perm)
}

func (rt *batchCatalogRuntime) GetAssetArtifact(_ context.Context, _ domain.Repository, asset domain.Asset) (domain.Artifact, error) {
	rt.singleArtifactCalls++
	if asset.ArtifactID == nil {
		return domain.Artifact{}, domain.NotFound("not found")
	}
	art, ok := rt.artifacts[*asset.ArtifactID]
	if !ok {
		return domain.Artifact{}, domain.NotFound("not found")
	}
	return art, nil
}

func (rt *batchCatalogRuntime) GetAssetArtifacts(_ context.Context, _ domain.Repository, assets []domain.Asset) (map[domain.AssetID]domain.Artifact, error) {
	rt.batchArtifactCalls++
	out := make(map[domain.AssetID]domain.Artifact, len(assets))
	for _, a := range assets {
		if a.ArtifactID == nil || rt.denied[a.Path] {
			continue
		}
		if art, ok := rt.artifacts[*a.ArtifactID]; ok {
			out[a.ID] = art
		}
	}
	return out, nil
}

func TestOCICatalogBatchesLegacyArtifactsAndDeduplicatesAuthorizations(t *testing.T) {
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "docker-hosted", Type: domain.RepoTypeHosted}
	rt := &batchCatalogRuntime{
		listingRuntime: &listingRuntime{
			mockRuntime: newMockRuntime(),
			assets:      make(map[domain.RepoID][]domain.Asset),
			denied:      make(map[string]bool),
		},
		artifacts: make(map[domain.ArtifactID]domain.Artifact),
	}
	appArt := domain.Artifact{ID: domain.NewArtifactID(), RepoID: repo.ID, Name: "team/app", Version: "latest"}
	legacyArt := domain.Artifact{ID: domain.NewArtifactID(), RepoID: repo.ID, Name: "team/legacy-only", Version: "sha256"}
	hiddenArt := domain.Artifact{ID: domain.NewArtifactID(), RepoID: repo.ID, Name: "team/hidden", Version: "sha256"}
	rt.artifacts[appArt.ID] = appArt
	rt.artifacts[legacyArt.ID] = legacyArt
	rt.artifacts[hiddenArt.ID] = hiddenArt

	for i := range 100 {
		digest := fmt.Sprintf("%064x", i+1)
		rt.assets[repo.ID] = append(rt.assets[repo.ID],
			domain.Asset{ID: domain.NewAssetID(), RepoID: repo.ID, ArtifactID: &appArt.ID, Path: fmt.Sprintf("manifests/tags/team/app/v%03d", i)},
			domain.Asset{ID: domain.NewAssetID(), RepoID: repo.ID, ArtifactID: &appArt.ID, Path: publishedManifestDigestPath("team/app", digest)},
			domain.Asset{ID: domain.NewAssetID(), RepoID: repo.ID, ArtifactID: &appArt.ID, Path: globalManifestPrefix + digest},
		)
	}
	for i := range 50 {
		digest := fmt.Sprintf("%064x", i+1000)
		rt.assets[repo.ID] = append(rt.assets[repo.ID],
			domain.Asset{ID: domain.NewAssetID(), RepoID: repo.ID, ArtifactID: &legacyArt.ID, Path: globalManifestPrefix + digest},
		)
		hiddenPath := globalManifestPrefix + fmt.Sprintf("%064x", i+2000)
		rt.assets[repo.ID] = append(rt.assets[repo.ID],
			domain.Asset{ID: domain.NewAssetID(), RepoID: repo.ID, ArtifactID: &hiddenArt.ID, Path: hiddenPath},
		)
		rt.denied[hiddenPath] = true
	}

	w := serveTestV2(New(), rt, repo, http.MethodGet, "_catalog?n=50&view=images", nil)
	if w.Code != http.StatusOK || w.Body.String() != `{"repositories":["team/app","team/legacy-only"]}` {
		t.Fatalf("catalog response: %d %s", w.Code, w.Body.String())
	}
	if rt.singleArtifactCalls != 0 {
		t.Fatalf("expected 0 N+1 single GetAssetArtifact calls, got %d", rt.singleArtifactCalls)
	}
	if rt.batchArtifactCalls == 0 {
		t.Fatalf("expected batched GetAssetArtifacts call for legacy manifests")
	}
	// 1 Authorize for repo read + 1 for team/app + 1 for team/legacy-only (NOT 350!).
	if rt.authorizeCalls > 10 {
		t.Fatalf("expected deduplicated authorization checks (<=10), got %d", rt.authorizeCalls)
	}
}
