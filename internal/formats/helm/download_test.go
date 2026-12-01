package helm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func TestProxyChartDownloadUsesIndexedSubdirectory(t *testing.T) {
	rt := newMockRuntime()
	repo := domain.Repository{
		ID: domain.NewRepoID(), Type: domain.RepoTypeProxy,
		Upstream: &domain.UpstreamConfig{URL: "https://charts.example.com/helm/stable"},
	}
	chart := buildChartTgz(t, "widget", "name: widget\nversion: 1.2.3\n")
	var attempted []string
	rt.repoUpstream[repo.ID] = map[string]func() (*spi.UpstreamResponse, error){
		"index.yaml": upstreamIndex(chart, "release", "./packages/2026/mirror-widget.tgz?download=1"),
		"helm/stable/packages/2026/mirror-widget.tgz?download=1": func() (*spi.UpstreamResponse, error) {
			attempted = append(attempted, "indexed")
			return upstreamBody(http.StatusOK, chart), nil
		},
		testChartPath: func() (*spi.UpstreamResponse, error) {
			attempted = append(attempted, "guessed")
			return upstreamBody(http.StatusOK, []byte("different archive")), nil
		},
	}

	idx := indexResponse(New(), rt, spi.ProtocolRequest{Repository: repo, RelPath: "index.yaml"}, "")
	urls := parseIndexYAML(idx.Body.Bytes())["widget"]
	if idx.Code != http.StatusOK || len(urls) != 1 || len(urls[0].URLs) != 1 || urls[0].URLs[0] != testChartPath {
		t.Fatalf("proxy index = %d %s", idx.Code, idx.Body.String())
	}
	// A fresh driver can recover the original reference from the cached upstream index.
	dl := indexResponse(New(), rt, spi.ProtocolRequest{Repository: repo, RelPath: urls[0].URLs[0]}, "")
	if dl.Code != http.StatusOK || !bytes.Equal(dl.Body.Bytes(), chart) || strings.Join(attempted, ",") != "indexed" {
		t.Fatalf("download = %d, attempted %v, body %q", dl.Code, attempted, dl.Body.String())
	}
	// Downloads from an older index still work when it exposed the upstream basename.
	dl = indexResponse(New(), rt, spi.ProtocolRequest{Repository: repo, RelPath: "charts/mirror-widget.tgz"}, "")
	if dl.Code != http.StatusOK || !bytes.Equal(dl.Body.Bytes(), chart) {
		t.Fatalf("legacy path download = %d %q", dl.Code, dl.Body.String())
	}
}

func TestGroupChartDownloadFollowsIndexWinnerAndFallsBackInOrder(t *testing.T) {
	primary := buildChartTgz(t, "widget", "name: widget\nversion: 1.2.3\ndescription: primary\n")
	different := buildChartTgz(t, "widget", "name: widget\nversion: 1.2.3\ndescription: different\n")
	for _, tc := range []struct {
		name          string
		primaryStatus int
		digest        bool
		secondary     []byte
		wantStatus    int
		wantArchive   []byte
		wantAttempts  string
	}{
		{"first advertised member wins", http.StatusOK, true, different, http.StatusOK, primary, "primary"},
		{"missing first chart falls back to matching bytes", http.StatusNotFound, true, primary, http.StatusOK, primary, "primary,secondary"},
		{"unavailable first chart falls back without digest", http.StatusServiceUnavailable, false, different, http.StatusOK, different, "primary,secondary"},
		{"different digest cannot satisfy the group index", http.StatusNotFound, true, different, http.StatusNotFound, nil, "primary,unlisted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := newMockRuntime()
			group := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeGroup}
			unlisted := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeProxy}
			first := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeProxy}
			second := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeProxy}
			rt.groupMap[group.ID] = []domain.Repository{unlisted, first, second}

			var primaryDigest []byte
			if tc.digest {
				primaryDigest = primary
			}
			var attempted []string
			download := func(label string, status int, body []byte) func() (*spi.UpstreamResponse, error) {
				return func() (*spi.UpstreamResponse, error) {
					attempted = append(attempted, label)
					return upstreamBody(status, body), nil
				}
			}
			rt.repoUpstream[unlisted.ID] = map[string]func() (*spi.UpstreamResponse, error){
				testChartPath: download("unlisted", http.StatusOK, different),
			}
			rt.repoUpstream[first.ID] = map[string]func() (*spi.UpstreamResponse, error){
				"index.yaml":     upstreamIndex(primaryDigest, "first metadata", "v1/primary.tgz"),
				"v1/primary.tgz": download("primary", tc.primaryStatus, primary),
				testChartPath:    download("guessed first", http.StatusOK, different),
			}
			rt.repoUpstream[second.ID] = map[string]func() (*spi.UpstreamResponse, error){
				"index.yaml":       upstreamIndex(tc.secondary, "second metadata", "https://cdn.example.com/v2/secondary.tgz"),
				"v2/secondary.tgz": download("secondary", http.StatusOK, tc.secondary),
			}
			d := New()
			idx := indexResponse(d, rt, spi.ProtocolRequest{Repository: group, RelPath: "index.yaml"}, "")
			entries := parseIndexYAML(idx.Body.Bytes())["widget"]
			if idx.Code != http.StatusOK || len(entries) != 1 || entries[0].Description != "first metadata" || len(entries[0].URLs) != 1 {
				t.Fatalf("group index = %d %s", idx.Code, idx.Body.String())
			}

			dl := indexResponse(d, rt, spi.ProtocolRequest{Repository: group, RelPath: entries[0].URLs[0]}, "")
			if dl.Code != tc.wantStatus || strings.Join(attempted, ",") != tc.wantAttempts {
				t.Fatalf("download = %d, attempted %v, body %q", dl.Code, attempted, dl.Body.String())
			}
			if tc.wantArchive != nil && !bytes.Equal(dl.Body.Bytes(), tc.wantArchive) {
				t.Fatal("download did not match the expected member's bytes")
			}
		})
	}
}

func upstreamIndex(digestBody []byte, description, reference string) func() (*spi.UpstreamResponse, error) {
	var digest string
	if digestBody != nil {
		digest = fmt.Sprintf("%x", sha256.Sum256(digestBody))
	}
	yaml := fmt.Sprintf("apiVersion: v1\nentries:\n  widget:\n  - description: %s\n    digest: %s\n    version: 1.2.3\n    urls:\n    - %q\n", description, digest, reference)
	return func() (*spi.UpstreamResponse, error) {
		return upstreamBody(http.StatusOK, []byte(yaml)), nil
	}
}

func upstreamBody(status int, body []byte) *spi.UpstreamResponse {
	return &spi.UpstreamResponse{StatusCode: status, Body: io.NopCloser(bytes.NewReader(body))}
}

type chartScopeKey struct{}

type nestedHelmRuntime struct {
	*mockRuntime
	repos   map[domain.RepoID]domain.Repository
	blocked domain.RepoID
}

func (rt *nestedHelmRuntime) ProtocolAssetContext(ctx context.Context, _ domain.Repository, path string) context.Context {
	return context.WithValue(ctx, chartScopeKey{}, path)
}

func (rt *nestedHelmRuntime) ProtocolDiscoveryContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, chartScopeKey{}, "")
}

func (rt *nestedHelmRuntime) ResolveGroupMembers(ctx context.Context, root domain.Repository, _ domain.Principal) ([]domain.Repository, error) {
	var members []domain.Repository
	err := domain.WalkGroup(root, func(id domain.RepoID) (domain.Repository, error) {
		return rt.repos[id], nil
	}, func(repo domain.Repository) (bool, error) {
		return repo.ID != rt.blocked || ctx.Value(chartScopeKey{}) != testChartPath, nil
	}, func(repo domain.Repository) { members = append(members, repo) })
	return members, err
}

func TestGroupIndexSkipsNestedMemberExcludedAtChartPath(t *testing.T) {
	rt := &nestedHelmRuntime{mockRuntime: newMockRuntime(), repos: make(map[domain.RepoID]domain.Repository)}
	first := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeProxy, Format: "helm"}
	second := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeProxy, Format: "helm"}
	nested := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeGroup, Format: "helm", MemberIDs: []domain.RepoID{first.ID}}
	root := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeGroup, Format: "helm", MemberIDs: []domain.RepoID{nested.ID, second.ID}}
	for _, repo := range []domain.Repository{first, second, nested} {
		rt.repos[repo.ID] = repo
	}
	firstBytes := buildChartTgz(t, "widget", "name: widget\nversion: 1.2.3\ndescription: first\n")
	secondBytes := buildChartTgz(t, "widget", "name: widget\nversion: 1.2.3\ndescription: second\n")
	rt.repoUpstream[first.ID] = map[string]func() (*spi.UpstreamResponse, error){
		"index.yaml": upstreamIndex(firstBytes, "first", "first.tgz"),
		"first.tgz":  func() (*spi.UpstreamResponse, error) { t.Fatal("excluded upstream fetched"); return nil, nil },
	}
	rt.repoUpstream[second.ID] = map[string]func() (*spi.UpstreamResponse, error){
		"index.yaml": upstreamIndex(secondBytes, "second", "second.tgz"),
		"second.tgz": func() (*spi.UpstreamResponse, error) { return upstreamBody(http.StatusOK, secondBytes), nil },
	}
	d := New()
	req := spi.ProtocolRequest{Repository: root, RelPath: "index.yaml"}
	warm := indexResponse(d, rt, req, "")
	if !strings.Contains(warm.Body.String(), "first") {
		t.Fatalf("initial index = %d %s", warm.Code, warm.Body)
	}
	rt.blocked = first.ID
	index := indexResponse(d, rt, req, warm.Header().Get("ETag"))
	entries := parseIndexYAML(index.Body.Bytes())["widget"]
	if index.Code != http.StatusOK || len(entries) != 1 || entries[0].Description != "second" {
		t.Fatalf("filtered index = %d %s", index.Code, index.Body)
	}
	req.RelPath = entries[0].URLs[0]
	got := indexResponse(d, rt, req, "")
	if got.Code != http.StatusOK || !bytes.Equal(got.Body.Bytes(), secondBytes) {
		t.Fatalf("download did not use visible member: %d", got.Code)
	}
}

func TestProxyRefreshesFreshCacheWhenIndexDigestChanges(t *testing.T) {
	rt := newMockRuntime()
	repo := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeProxy}
	old := buildChartTgz(t, "widget", "name: widget\nversion: 1.2.3\ndescription: old\n")
	next := buildChartTgz(t, "widget", "name: widget\nversion: 1.2.3\ndescription: new\n")
	if _, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{Repository: repo, RelPath: testChartPath, Body: bytes.NewReader(old)}); err != nil {
		t.Fatal(err)
	}
	requests := 0
	rt.repoUpstream[repo.ID] = map[string]func() (*spi.UpstreamResponse, error){
		"index.yaml": upstreamIndex(next, "new metadata", "packages/widget.tgz"),
		"packages/widget.tgz": func() (*spi.UpstreamResponse, error) {
			requests++
			return upstreamBody(http.StatusOK, next), nil
		},
	}
	d := New()
	for range 2 {
		got := indexResponse(d, rt, spi.ProtocolRequest{Repository: repo, RelPath: testChartPath}, "")
		if got.Code != http.StatusOK || !bytes.Equal(got.Body.Bytes(), next) {
			t.Fatalf("download = %d %q", got.Code, got.Body)
		}
	}
	if requests != 1 {
		t.Fatalf("refresh requests = %d", requests)
	}
}

type replacedChartRuntime struct {
	*mockRuntime
	replacement domain.Asset
	body        string
}

func (rt *replacedChartRuntime) GetAsset(ctx context.Context, repo domain.Repository, path string) (domain.Asset, io.ReadCloser, error) {
	if path == testChartPath {
		return rt.replacement, io.NopCloser(strings.NewReader(rt.body)), nil
	}
	return rt.mockRuntime.GetAsset(ctx, repo, path)
}

func TestChartVerifiesAssetReturnedByReadAfterConcurrentReplacement(t *testing.T) {
	rt := &replacedChartRuntime{mockRuntime: newMockRuntime(), body: "unverified replacement"}
	rt.replacement = domain.Asset{Path: testChartPath, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(rt.body)))}
	repo := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeProxy}
	old := buildChartTgz(t, "widget", "name: widget\nversion: 1.2.3\n")
	if _, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{Repository: repo, RelPath: testChartPath, Body: bytes.NewReader(old)}); err != nil {
		t.Fatal(err)
	}
	rt.upstream["index.yaml"] = upstreamIndex(old, "selected", "pkg.tgz")
	got := indexResponse(New(), rt, spi.ProtocolRequest{Repository: repo, RelPath: testChartPath}, "")
	if got.Code != http.StatusBadRequest || strings.Contains(got.Body.String(), rt.body) {
		t.Fatalf("concurrent replacement response = %d %q", got.Code, got.Body)
	}
}

func TestRedirectedProxyIndexRetainsBaseAndQuotedURL(t *testing.T) {
	rt := newMockRuntime()
	repo := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeProxy,
		Upstream: &domain.UpstreamConfig{URL: "https://charts.example.com/stable"}}
	body := buildChartTgz(t, "widget", "name: widget\nversion: 1.2.3\n")
	rt.upstream["index.yaml"] = func() (*spi.UpstreamResponse, error) {
		index := fmt.Sprintf("entries:\n  widget:\n  - version: 1.2.3\n    digest: %x\n    urls: [\".\\/packages/widget.tgz?versions=1,2\"] # mirror\n", sha256.Sum256(body))
		res := upstreamBody(http.StatusOK, []byte(index))
		res.URL = "https://user:secret@charts.example.com/releases/current/index.yaml?credential=hidden#fragment"
		res.ETag = `"upstream"`
		return res, nil
	}
	rt.upstream["releases/current/packages/widget.tgz?versions=1,2"] = func() (*spi.UpstreamResponse, error) {
		return upstreamBody(http.StatusOK, body), nil
	}
	req := spi.ProtocolRequest{Repository: repo, RelPath: "index.yaml"}
	index := indexResponse(New(), rt, req, "")
	if index.Code != http.StatusOK || !strings.Contains(index.Body.String(), testChartPath) {
		t.Fatalf("redirected index = %d %s", index.Code, index.Body)
	}
	stored := rt.assets[repo.ID]["index.yaml"]
	if stored.asset.UpstreamETag != `"upstream"` || cachedIndexBase(string(stored.data)) != "https://charts.example.com/releases/current/" ||
		strings.Contains(string(stored.data), "credential=") || strings.Contains(string(stored.data), "user:secret") || strings.Contains(string(stored.data), "#fragment") {
		t.Fatal("cached index retained redirect credentials or did not preserve the raw validator")
	}
	req.RelPath = testChartPath
	got := indexResponse(New(), rt, req, "")
	if got.Code != http.StatusOK || !bytes.Equal(got.Body.Bytes(), body) {
		t.Fatalf("redirect-relative download = %d %q", got.Code, got.Body)
	}
}

func TestProxyIndexKeepsAmbiguousChartCoordinatesSeparate(t *testing.T) {
	rt := newMockRuntime()
	repo := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeProxy}
	first := buildChartTgz(t, "widget", "name: widget\nversion: 1.2.3-2.0.0\n")
	second := buildChartTgz(t, "widget-1.2.3", "name: widget-1.2.3\nversion: 2.0.0\n")
	index := fmt.Sprintf("entries:\n  widget:\n  - version: 1.2.3-2.0.0\n    urls: [first.tgz]\n    digest: %x\n  widget-1.2.3:\n  - version: 2.0.0\n    urls: [second.tgz]\n    digest: %x\n", sha256.Sum256(first), sha256.Sum256(second))
	rt.upstream["index.yaml"] = func() (*spi.UpstreamResponse, error) { return upstreamBody(http.StatusOK, []byte(index)), nil }
	rt.upstream["first.tgz"] = func() (*spi.UpstreamResponse, error) { return upstreamBody(http.StatusOK, first), nil }
	rt.upstream["second.tgz"] = func() (*spi.UpstreamResponse, error) { return upstreamBody(http.StatusOK, second), nil }
	d := New()
	req := spi.ProtocolRequest{Repository: repo, RelPath: "index.yaml"}
	got := indexResponse(d, rt, req, "")
	entries := parseIndexYAML(got.Body.Bytes())
	if got.Code != http.StatusOK || len(entries["widget"]) != 1 || len(entries["widget-1.2.3"]) != 1 {
		t.Fatalf("collision index = %d %s", got.Code, got.Body)
	}
	for _, item := range []struct {
		name string
		want []byte
	}{{"widget", first}, {"widget-1.2.3", second}} {
		req.RelPath = entries[item.name][0].URLs[0]
		got := indexResponse(d, rt, req, "")
		if got.Code != http.StatusOK || !bytes.Equal(got.Body.Bytes(), item.want) {
			t.Fatalf("%s at %s returned %d %q", item.name, req.RelPath, got.Code, got.Body)
		}
	}
}

type unavailableHostedChart struct {
	*mockRuntime
	hostedID    domain.RepoID
	unavailable bool
}

func (rt *unavailableHostedChart) GetAsset(ctx context.Context, repo domain.Repository, path string) (domain.Asset, io.ReadCloser, error) {
	if rt.unavailable && repo.ID == rt.hostedID && path == testChartPath {
		return domain.Asset{}, nil, domain.StorageError("open fixture blob", nil)
	}
	return rt.mockRuntime.GetAsset(ctx, repo, path)
}

func TestGroupKeepsHostedIndexDigestWhenBlobCannotOpen(t *testing.T) {
	primary := buildChartTgz(t, "widget", "name: widget\nversion: 1.2.3\ndescription: primary\n")
	other := buildChartTgz(t, "widget", "name: widget\nversion: 1.2.3\ndescription: other\n")
	for _, tc := range []struct {
		name string
		body []byte
		want int
	}{{"matching fallback", primary, http.StatusOK}, {"different fallback", other, http.StatusNotFound}} {
		t.Run(tc.name, func(t *testing.T) {
			hosted := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeHosted}
			proxy := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeProxy}
			group := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeGroup}
			rt := &unavailableHostedChart{mockRuntime: newMockRuntime(), hostedID: hosted.ID}
			rt.groupMap[group.ID] = []domain.Repository{hosted, proxy}
			asset, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{Repository: hosted, RelPath: testChartPath, Body: bytes.NewReader(primary)})
			if err != nil {
				t.Fatal(err)
			}
			rt.upstream["index.yaml"] = upstreamIndex(tc.body, "proxy", "pkg.tgz")
			rt.upstream["pkg.tgz"] = func() (*spi.UpstreamResponse, error) { return upstreamBody(http.StatusOK, tc.body), nil }

			d := New()
			req := spi.ProtocolRequest{Repository: group, RelPath: "index.yaml"}
			index := indexResponse(d, rt, req, "")
			if index.Code != http.StatusOK || !strings.Contains(index.Body.String(), asset.SHA256) {
				t.Fatalf("group index = %d %s", index.Code, index.Body)
			}
			rt.unavailable = true
			req.RelPath = testChartPath
			got := indexResponse(d, rt, req, "")
			if got.Code != tc.want || got.Code == http.StatusOK && !bytes.Equal(got.Body.Bytes(), primary) {
				t.Fatalf("fallback = %d %q", got.Code, got.Body)
			}
		})
	}
}

func TestGroupPublishesDistinctRoutesForLegacyHostedAndProxy(t *testing.T) {
	rt := newMockRuntime()
	hosted := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeHosted}
	proxy := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeProxy}
	group := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeGroup}
	rt.groupMap[group.ID] = []domain.Repository{hosted, proxy}
	proxyBody := buildChartTgz(t, "widget", "name: widget\nversion: 1.2.3-2.0.0\n")
	hostedBody := buildChartTgz(t, "widget-1.2.3", "name: widget-1.2.3\nversion: 2.0.0\n")
	sharedPath := "charts/widget-1.2.3-2.0.0.tgz"
	if _, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{Repository: hosted, RelPath: sharedPath, Body: bytes.NewReader(hostedBody), Coordinate: buildCoord(ChartMeta{Name: "widget-1.2.3", Version: "2.0.0"})}); err != nil {
		t.Fatal(err)
	}
	index := fmt.Sprintf("entries:\n  widget:\n  - version: 1.2.3-2.0.0\n    urls: [source.tgz]\n    digest: %x\n", sha256.Sum256(proxyBody))
	rt.upstream["index.yaml"] = func() (*spi.UpstreamResponse, error) { return upstreamBody(http.StatusOK, []byte(index)), nil }
	rt.upstream["source.tgz"] = func() (*spi.UpstreamResponse, error) { return upstreamBody(http.StatusOK, proxyBody), nil }
	req := spi.ProtocolRequest{Repository: group, RelPath: "index.yaml"}
	rec := indexResponse(New(), rt, req, "")
	entries := parseIndexYAML(rec.Body.Bytes())
	if rec.Code != http.StatusOK || len(entries["widget"]) != 1 || len(entries["widget-1.2.3"]) != 1 {
		t.Fatalf("group index = %d %s", rec.Code, rec.Body)
	}
	proxyURL, hostedURL := entries["widget"][0].URLs[0], entries["widget-1.2.3"][0].URLs[0]
	if proxyURL != sharedPath || hostedURL == proxyURL {
		t.Fatalf("expected distinct routes with the canonical flat name preserved, got %s and %s", proxyURL, hostedURL)
	}
	for _, item := range []struct {
		url  string
		want []byte
	}{{proxyURL, proxyBody}, {hostedURL, hostedBody}} {
		req.RelPath = item.url
		got := indexResponse(New(), rt, req, "")
		if got.Code != http.StatusOK || !bytes.Equal(got.Body.Bytes(), item.want) {
			t.Fatalf("%s returned %d %q", item.url, got.Code, got.Body)
		}
	}
}

type legacyHostedDeliveryRuntime struct {
	*mockRuntime
	opened      int
	delivered   int
	quarantined bool
}

func (rt *legacyHostedDeliveryRuntime) GetAsset(ctx context.Context, repo domain.Repository, relPath string) (domain.Asset, io.ReadCloser, error) {
	rt.opened++
	return rt.mockRuntime.GetAsset(ctx, repo, relPath)
}

func (rt *legacyHostedDeliveryRuntime) ServeAsset(w http.ResponseWriter, r *http.Request, repo domain.Repository, relPath string, opts spi.ServeAssetOptions) error {
	rt.delivered++
	asset, err := rt.HeadAsset(r.Context(), repo, relPath)
	if err != nil {
		return err
	}
	if opts.ExpectedSHA256 != asset.SHA256 {
		return domain.ChecksumMismatch("delivery did not receive the chosen asset digest")
	}
	if rt.quarantined {
		w.Header().Set("X-Arka-Error-Code", string(domain.ErrCodeQuarantined))
		return domain.Quarantined("fixture is quarantined")
	}
	return spi.ServeAsset(w, r, rt.mockRuntime, repo, relPath, opts)
}

func TestLegacyHostedGroupDelegatesWithoutOpeningBlob(t *testing.T) {
	rt := &legacyHostedDeliveryRuntime{mockRuntime: newMockRuntime()}
	hosted := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeHosted}
	group := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeGroup}
	rt.groupMap[group.ID] = []domain.Repository{hosted}
	name, version := "widget-1.2.3", "2.0.0"
	asset, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{Repository: hosted, RelPath: legacyChartPath(name, version),
		Body: bytes.NewReader(buildChartTgz(t, name, "name: widget-1.2.3\nversion: 2.0.0\n")), Coordinate: buildCoord(ChartMeta{Name: name, Version: version})})
	if err != nil {
		t.Fatal(err)
	}
	relPath := chartPath(name, version)
	for _, tc := range []struct {
		method, etag string
		quarantined  bool
		want         int
	}{
		{http.MethodHead, "", false, http.StatusOK},
		{http.MethodGet, fmt.Sprintf("%q", asset.SHA256), false, http.StatusNotModified},
		{http.MethodGet, "", true, http.StatusForbidden},
	} {
		rt.quarantined = tc.quarantined
		req := httptest.NewRequest(tc.method, "/"+relPath, nil)
		req.Header.Set("If-None-Match", tc.etag)
		rec := httptest.NewRecorder()
		New().Serve(rec, req, spi.ProtocolRequest{Repository: group, RelPath: relPath}, rt)
		if rec.Code != tc.want {
			t.Fatalf("%s: status %d, want %d (%s)", tc.method, rec.Code, tc.want, rec.Body)
		}
		if tc.quarantined && rec.Header().Get("X-Arka-Error-Code") != string(domain.ErrCodeQuarantined) {
			t.Fatal("missing delivery quarantine header")
		}
	}
	if rt.opened != 0 || rt.delivered != 3 {
		t.Fatalf("blob opens = %d, delegated deliveries = %d", rt.opened, rt.delivered)
	}
}

func TestHostedAndGroupIndexesPreferCanonicalPathWithinMember(t *testing.T) {
	rt := newMockRuntime()
	hosted := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeHosted}
	group := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeGroup}
	rt.groupMap[group.ID] = []domain.Repository{hosted}
	name, version := "widget-1.2.3", "2.0.0"
	meta := ChartMeta{Name: name, Version: version}
	legacy, canonical := legacyChartPath(name, version), chartPath(name, version)
	legacyBody := buildChartTgz(t, name, "name: widget-1.2.3\nversion: 2.0.0\ndescription: legacy\n")
	canonicalBody := buildChartTgz(t, name, "name: widget-1.2.3\nversion: 2.0.0\ndescription: canonical\n")
	if legacy == canonical {
		t.Fatal("fixture requires two storage paths")
	}
	for _, item := range []struct {
		path string
		body []byte
	}{{legacy, legacyBody}, {canonical, canonicalBody}} {
		if _, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{Repository: hosted, RelPath: item.path,
			Body: bytes.NewReader(item.body), Coordinate: buildCoord(meta)}); err != nil {
			t.Fatal(err)
		}
	}
	for _, repo := range []domain.Repository{hosted, group} {
		d := New()
		req := spi.ProtocolRequest{Repository: repo, RelPath: "index.yaml"}
		res := indexResponse(d, rt, req, "")
		entries := parseIndexYAML(res.Body.Bytes())[name]
		if res.Code != http.StatusOK || len(entries) != 1 || entries[0].Digest != fmt.Sprintf("%x", sha256.Sum256(canonicalBody)) ||
			!slices.Equal(entries[0].URLs, []string{canonical}) {
			t.Fatalf("%s index = %d %s", repo.Type, res.Code, res.Body)
		}
		req.RelPath = entries[0].URLs[0]
		dl := indexResponse(d, rt, req, "")
		if dl.Code != http.StatusOK || !bytes.Equal(dl.Body.Bytes(), canonicalBody) {
			t.Fatalf("%s download = %d %q", repo.Type, dl.Code, dl.Body)
		}
	}
}

func TestGroupPinsHostedFallbackDigestWhenProxyChartIsUnavailable(t *testing.T) {
	name, version := "widget-1.2.3", "2.0.0"
	chart := buildChartTgz(t, name, "name: widget-1.2.3\nversion: 2.0.0\n")
	digest := fmt.Sprintf("%x", sha256.Sum256(chart))
	for _, tc := range []struct {
		name, upstreamDigest   string
		wantStatus, deliveries int
	}{
		{"no index digest", "", http.StatusOK, 1},
		{"matching index digest", digest, http.StatusOK, 1},
		{"conflicting index digest", strings.Repeat("a", 64), http.StatusNotFound, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := &legacyHostedDeliveryRuntime{mockRuntime: newMockRuntime()}
			hosted := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeHosted}
			proxy := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeProxy}
			group := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeGroup}
			rt.groupMap[group.ID] = []domain.Repository{proxy, hosted}
			_, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{Repository: hosted, RelPath: legacyChartPath(name, version),
				Body: bytes.NewReader(chart), Coordinate: buildCoord(ChartMeta{Name: name, Version: version})})
			if err != nil {
				t.Fatal(err)
			}
			index := fmt.Sprintf("entries:\n  %s:\n  - version: %s\n    urls: [missing.tgz]\n    digest: %q\n", name, version, tc.upstreamDigest)
			rt.upstream["index.yaml"] = func() (*spi.UpstreamResponse, error) {
				return upstreamBody(http.StatusOK, []byte(index)), nil
			}
			req := spi.ProtocolRequest{Repository: group, RelPath: chartPath(name, version)}
			got := indexResponse(New(), rt, req, "")
			if got.Code != tc.wantStatus || rt.delivered != tc.deliveries ||
				got.Code == http.StatusOK && !bytes.Equal(got.Body.Bytes(), chart) {
				t.Fatalf("download status = %d, deliveries = %d, body = %q", got.Code, rt.delivered, got.Body.Bytes())
			}
		})
	}
}
