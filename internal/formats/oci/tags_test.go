package oci

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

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
