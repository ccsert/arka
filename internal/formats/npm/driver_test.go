package npm

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type storedObject struct {
	asset domain.Asset
	coord *spi.Coordinate
	data  []byte
}

type mockRuntime struct {
	mu          sync.RWMutex
	assets      map[domain.RepoID]map[string]storedObject
	groupMap    map[domain.RepoID][]domain.Repository
	upstream    map[string]func() (*spi.UpstreamResponse, error)
	upstreamHit map[string]int
	authErr     error
}

func newMockRuntime() *mockRuntime {
	return &mockRuntime{
		assets:      make(map[domain.RepoID]map[string]storedObject),
		groupMap:    make(map[domain.RepoID][]domain.Repository),
		upstream:    make(map[string]func() (*spi.UpstreamResponse, error)),
		upstreamHit: make(map[string]int),
	}
}

func (m *mockRuntime) PutAsset(_ context.Context, req spi.PutAssetRequest) (domain.Asset, error) {
	data, err := io.ReadAll(req.Body)
	if err != nil {
		return domain.Asset{}, err
	}
	s256 := sha256.Sum256(data)
	s1 := sha1.Sum(data)
	sm := md5.Sum(data)
	hex256 := hex.EncodeToString(s256[:])
	hex1 := hex.EncodeToString(s1[:])
	hexM := hex.EncodeToString(sm[:])

	if req.ExpectedSHA256 != "" && !strings.EqualFold(req.ExpectedSHA256, hex256) {
		return domain.Asset{}, domain.ChecksumMismatch("sha256 mismatch")
	}
	if req.ExpectedSHA1 != "" && !strings.EqualFold(req.ExpectedSHA1, hex1) {
		return domain.Asset{}, domain.ChecksumMismatch("sha1 mismatch")
	}
	if req.ExpectedMD5 != "" && !strings.EqualFold(req.ExpectedMD5, hexM) {
		return domain.Asset{}, domain.ChecksumMismatch("md5 mismatch")
	}

	asset := domain.Asset{
		ID:          domain.NewAssetID(),
		RepoID:      req.Repository.ID,
		Path:        req.RelPath,
		ContentType: req.ContentType,
		SizeBytes:   int64(len(data)),
		SHA256:      hex256,
		SHA1:        hex1,
		MD5:         hexM,
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.assets[req.Repository.ID] == nil {
		m.assets[req.Repository.ID] = make(map[string]storedObject)
	}
	m.assets[req.Repository.ID][req.RelPath] = storedObject{
		asset: asset,
		coord: req.Coordinate,
		data:  data,
	}
	return asset, nil
}

func (m *mockRuntime) GetAsset(_ context.Context, repo domain.Repository, relPath string) (domain.Asset, io.ReadCloser, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	obj, ok := m.assets[repo.ID][relPath]
	if !ok {
		return domain.Asset{}, nil, domain.NotFound("not found")
	}
	return obj.asset, io.NopCloser(bytes.NewReader(obj.data)), nil
}

func (m *mockRuntime) HeadAsset(_ context.Context, repo domain.Repository, relPath string) (domain.Asset, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	obj, ok := m.assets[repo.ID][relPath]
	if !ok {
		return domain.Asset{}, domain.NotFound("not found")
	}
	return obj.asset, nil
}

func (m *mockRuntime) DeleteAsset(_ context.Context, repo domain.Repository, relPath string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.assets[repo.ID] != nil {
		delete(m.assets[repo.ID], relPath)
	}
	return nil
}

func (m *mockRuntime) ListAssets(_ context.Context, repoID domain.RepoID, prefix string, limit int) ([]domain.Asset, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []domain.Asset
	for p, obj := range m.assets[repoID] {
		if strings.HasPrefix(p, prefix) {
			out = append(out, obj.asset)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (m *mockRuntime) WalkRepositoryAssets(ctx context.Context, repoID domain.RepoID, prefix string, visit func(domain.Asset) error) error {
	assets, err := m.ListAssets(ctx, repoID, prefix, 0)
	if err != nil {
		return err
	}
	for _, asset := range assets {
		if err := visit(asset); err != nil {
			return err
		}
	}
	return nil
}

func (m *mockRuntime) ResolveGroupMembers(_ context.Context, group domain.Repository, _ domain.Principal) ([]domain.Repository, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.groupMap[group.ID], nil
}

func (m *mockRuntime) FetchUpstream(_ context.Context, _ domain.Repository, relPath string) (*spi.UpstreamResponse, error) {
	m.mu.Lock()
	fn, ok := m.upstream[relPath]
	if ok {
		m.upstreamHit[relPath]++
	}
	m.mu.Unlock()
	if !ok {
		return &spi.UpstreamResponse{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(""))}, nil
	}
	return fn()
}

func (m *mockRuntime) Authorize(_ context.Context, _ domain.Principal, _ domain.Repository, _ domain.Permission) error {
	return m.authErr
}

func (m *mockRuntime) PublishEvent(_ context.Context, _ spi.Event) {}

func TestParsePath(t *testing.T) {
	d := New()

	// Unscoped tarball
	clean, coord, err := d.ParsePath("lodash/-/lodash-4.17.21.tgz")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if clean != "lodash/-/lodash-4.17.21.tgz" {
		t.Fatalf("unexpected clean path: %s", clean)
	}
	if coord == nil || coord.Namespace != "" || coord.Name != "lodash" || coord.Version != "4.17.21" {
		t.Fatalf("unexpected coord: %+v", coord)
	}

	// Scoped tarball with %2f encoding
	clean, coord, err = d.ParsePath("@acme%2fui-kit/-/ui-kit-2.0.0-beta.1.tgz")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if clean != "@acme/ui-kit/-/ui-kit-2.0.0-beta.1.tgz" {
		t.Fatalf("unexpected clean path: %s", clean)
	}
	if coord == nil || coord.Namespace != "@acme" || coord.Name != "ui-kit" || coord.Version != "2.0.0-beta.1" {
		t.Fatalf("unexpected coord: %+v", coord)
	}

	// Scoped packument encoded
	clean, coord, err = d.ParsePath("@acme%2Fui-kit")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if clean != "@acme/ui-kit" || coord != nil {
		t.Fatalf("expected @acme/ui-kit with nil coord, got (%q, %+v)", clean, coord)
	}

	// Path traversal rejected
	if _, _, err := d.ParsePath("@acme/../secret/-/x.tgz"); err == nil {
		t.Fatal("expected traversal path to be rejected")
	}
	if _, _, err := d.ParsePath("%2e%2e/secret"); err == nil {
		t.Fatal("expected encoded traversal path to be rejected")
	}
}

func TestPublishMergeAndDownloadScoped(t *testing.T) {
	d := New()
	rt := newMockRuntime()
	repo := domain.Repository{
		ID:     domain.NewRepoID(),
		Name:   "npm-hosted",
		Format: "npm",
		Type:   domain.RepoTypeHosted,
	}
	baseURL := "https://arka.example.com"

	tb1 := []byte("fake-tgz-bytes-v1")
	s1 := sha1.Sum(tb1)
	shasum1 := hex.EncodeToString(s1[:])

	publishV1 := map[string]any{
		"_id":  "@acme/pkg",
		"name": "@acme/pkg",
		"dist-tags": map[string]string{
			"latest": "1.0.0",
		},
		"versions": map[string]any{
			"1.0.0": map[string]any{
				"name":    "@acme/pkg",
				"version": "1.0.0",
				"dist": map[string]any{
					"shasum":  shasum1,
					"tarball": "http://localhost:4873/@acme/pkg/-/pkg-1.0.0.tgz",
				},
			},
		},
		"_attachments": map[string]any{
			"@acme/pkg-1.0.0.tgz": map[string]any{
				"content_type": "application/octet-stream",
				"data":         base64.StdEncoding.EncodeToString(tb1),
				"length":       len(tb1),
			},
		},
	}
	body1, _ := json.Marshal(publishV1)
	req1 := httptest.NewRequest(http.MethodPut, "/repository/npm-hosted/@acme%2fpkg", bytes.NewReader(body1))
	rec1 := httptest.NewRecorder()
	d.Serve(rec1, req1, spi.ProtocolRequest{
		Repository: repo,
		RelPath:    "@acme%2fpkg",
		BaseURL:    baseURL,
	}, rt)
	if rec1.Code != http.StatusOK {
		t.Fatalf("publish v1 failed: %d %s", rec1.Code, rec1.Body.String())
	}

	// Verify tarball stored at @acme/pkg/-/pkg-1.0.0.tgz with proper coordinate.
	obj, ok := rt.assets[repo.ID]["@acme/pkg/-/pkg-1.0.0.tgz"]
	if !ok {
		t.Fatalf("expected tarball at @acme/pkg/-/pkg-1.0.0.tgz")
	}
	if obj.coord == nil || obj.coord.Namespace != "@acme" || obj.coord.Name != "pkg" || obj.coord.Version != "1.0.0" {
		t.Fatalf("unexpected coordinate: %+v", obj.coord)
	}

	// Publish v2 and verify merge into existing packument.
	tb2 := []byte("fake-tgz-bytes-v2")
	publishV2 := map[string]any{
		"_id":  "@acme/pkg",
		"name": "@acme/pkg",
		"dist-tags": map[string]string{
			"latest": "2.0.0",
		},
		"versions": map[string]any{
			"2.0.0": map[string]any{
				"name":    "@acme/pkg",
				"version": "2.0.0",
				"dist":    map[string]any{},
			},
		},
		"_attachments": map[string]any{
			"pkg-2.0.0.tgz": map[string]any{
				"data": base64.StdEncoding.EncodeToString(tb2),
			},
		},
	}
	body2, _ := json.Marshal(publishV2)
	req2 := httptest.NewRequest(http.MethodPut, "/repository/npm-hosted/@acme/pkg", bytes.NewReader(body2))
	rec2 := httptest.NewRecorder()
	d.Serve(rec2, req2, spi.ProtocolRequest{
		Repository: repo,
		RelPath:    "@acme/pkg",
		BaseURL:    baseURL,
	}, rt)
	if rec2.Code != http.StatusOK {
		t.Fatalf("publish v2 failed: %d %s", rec2.Code, rec2.Body.String())
	}

	// GET packument and check both versions & rewritten tarball URLs.
	getReq := httptest.NewRequest(http.MethodGet, "/repository/npm-hosted/@acme%2fpkg", nil)
	getRec := httptest.NewRecorder()
	d.Serve(getRec, getReq, spi.ProtocolRequest{
		Repository: repo,
		RelPath:    "@acme%2fpkg",
		BaseURL:    baseURL,
	}, rt)
	if getRec.Code != http.StatusOK {
		t.Fatalf("get packument failed: %d %s", getRec.Code, getRec.Body.String())
	}

	var pack struct {
		Name     string            `json:"name"`
		DistTags map[string]string `json:"dist-tags"`
		Versions map[string]struct {
			Dist struct {
				Tarball string `json:"tarball"`
				Shasum  string `json:"shasum"`
			} `json:"dist"`
		} `json:"versions"`
		Attachments json.RawMessage `json:"_attachments"`
	}
	if err := json.Unmarshal(getRec.Body.Bytes(), &pack); err != nil {
		t.Fatalf("unmarshal packument: %v", err)
	}
	if len(pack.Attachments) != 0 {
		t.Fatalf("expected _attachments stripped from packument")
	}
	if pack.DistTags["latest"] != "2.0.0" {
		t.Fatalf("expected latest=2.0.0, got %q", pack.DistTags["latest"])
	}
	wantURL1 := "https://arka.example.com/repository/npm-hosted/@acme/pkg/-/pkg-1.0.0.tgz"
	wantURL2 := "https://arka.example.com/repository/npm-hosted/@acme/pkg/-/pkg-2.0.0.tgz"
	if pack.Versions["1.0.0"].Dist.Tarball != wantURL1 {
		t.Fatalf("v1 tarball URL mismatch: got %q, want %q", pack.Versions["1.0.0"].Dist.Tarball, wantURL1)
	}
	if pack.Versions["2.0.0"].Dist.Tarball != wantURL2 {
		t.Fatalf("v2 tarball URL mismatch: got %q, want %q", pack.Versions["2.0.0"].Dist.Tarball, wantURL2)
	}

	// GET tarball
	tbReq := httptest.NewRequest(http.MethodGet, "/repository/npm-hosted/@acme/pkg/-/pkg-1.0.0.tgz", nil)
	tbRec := httptest.NewRecorder()
	d.Serve(tbRec, tbReq, spi.ProtocolRequest{
		Repository: repo,
		RelPath:    "@acme/pkg/-/pkg-1.0.0.tgz",
		BaseURL:    baseURL,
	}, rt)
	if tbRec.Code != http.StatusOK || !bytes.Equal(tbRec.Body.Bytes(), tb1) {
		t.Fatalf("download tarball mismatch: status=%d body=%q", tbRec.Code, tbRec.Body.String())
	}
}

func TestPublishChecksumMismatchRejected(t *testing.T) {
	d := New()
	rt := newMockRuntime()
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "npm-hosted", Format: "npm", Type: domain.RepoTypeHosted}

	payload := map[string]any{
		"name": "badpkg",
		"versions": map[string]any{
			"1.0.0": map[string]any{
				"name":    "badpkg",
				"version": "1.0.0",
				"dist": map[string]any{
					"shasum": "0000000000000000000000000000000000000000",
				},
			},
		},
		"_attachments": map[string]any{
			"badpkg-1.0.0.tgz": map[string]any{
				"data": base64.StdEncoding.EncodeToString([]byte("real-bytes")),
			},
		},
	}
	raw, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPut, "/repository/npm-hosted/badpkg", bytes.NewReader(raw))
	rec := httptest.NewRecorder()
	d.Serve(rec, req, spi.ProtocolRequest{Repository: repo, RelPath: "badpkg", BaseURL: "https://arka.local"}, rt)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on shasum mismatch, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestProxyAndGroupPackumentMerge(t *testing.T) {
	d := New()
	rt := newMockRuntime()

	hosted := domain.Repository{ID: domain.NewRepoID(), Name: "npm-hosted", Format: "npm", Type: domain.RepoTypeHosted}
	proxy := domain.Repository{ID: domain.NewRepoID(), Name: "npm-proxy", Format: "npm", Type: domain.RepoTypeProxy}
	group := domain.Repository{ID: domain.NewRepoID(), Name: "npm-group", Format: "npm", Type: domain.RepoTypeGroup}
	rt.groupMap[group.ID] = []domain.Repository{hosted, proxy}

	// Hosted has version 2.0.0-internal
	hostedPack := `{"name":"demo","dist-tags":{"latest":"2.0.0-internal"},"versions":{"2.0.0-internal":{"name":"demo","version":"2.0.0-internal","dist":{"tarball":"http://old/demo/-/demo-2.0.0-internal.tgz"}}}}`
	_, _ = d.ImportAsset(context.Background(), rt, hosted, "demo", "application/json", strings.NewReader(hostedPack), "")
	_, _ = d.ImportAsset(context.Background(), rt, hosted, "demo/-/demo-2.0.0-internal.tgz", "", strings.NewReader("internal-tgz"), "")

	// Proxy upstream has version 1.0.0
	upstreamPack := `{"name":"demo","dist-tags":{"latest":"1.0.0"},"versions":{"1.0.0":{"name":"demo","version":"1.0.0","dist":{"tarball":"https://registry.npmjs.org/demo/-/demo-1.0.0.tgz"}}}}`
	rt.upstream["demo"] = func() (*spi.UpstreamResponse, error) {
		return &spi.UpstreamResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/json",
			Body:        io.NopCloser(strings.NewReader(upstreamPack)),
		}, nil
	}
	rt.upstream["demo/-/demo-1.0.0.tgz"] = func() (*spi.UpstreamResponse, error) {
		return &spi.UpstreamResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/gzip",
			Body:        io.NopCloser(strings.NewReader("upstream-tgz")),
		}, nil
	}

	// Fetch through group -> merges both hosted and proxy, rewrites tarball URLs to npm-group!
	req := httptest.NewRequest(http.MethodGet, "/repository/npm-group/demo", nil)
	rec := httptest.NewRecorder()
	d.Serve(rec, req, spi.ProtocolRequest{Repository: group, RelPath: "demo", BaseURL: "https://arka.local"}, rt)
	if rec.Code != http.StatusOK {
		t.Fatalf("group packument failed: %d %s", rec.Code, rec.Body.String())
	}

	var merged struct {
		DistTags map[string]string `json:"dist-tags"`
		Versions map[string]struct {
			Dist struct {
				Tarball string `json:"tarball"`
			} `json:"dist"`
		} `json:"versions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &merged); err != nil {
		t.Fatalf("unmarshal group packument: %v", err)
	}
	// Hosted is first in group, so dist-tags.latest stays 2.0.0-internal.
	if merged.DistTags["latest"] != "2.0.0-internal" {
		t.Fatalf("expected hosted priority latest=2.0.0-internal, got %q", merged.DistTags["latest"])
	}
	if merged.Versions["1.0.0"].Dist.Tarball != "https://arka.local/repository/npm-group/demo/-/demo-1.0.0.tgz" {
		t.Fatalf("unexpected rewritten proxy tarball in group: %q", merged.Versions["1.0.0"].Dist.Tarball)
	}
	if merged.Versions["2.0.0-internal"].Dist.Tarball != "https://arka.local/repository/npm-group/demo/-/demo-2.0.0-internal.tgz" {
		t.Fatalf("unexpected rewritten hosted tarball in group: %q", merged.Versions["2.0.0-internal"].Dist.Tarball)
	}

	// Second call to proxy packument should hit cache (upstream called only once).
	proxyReq := httptest.NewRequest(http.MethodGet, "/repository/npm-proxy/demo", nil)
	proxyRec := httptest.NewRecorder()
	d.Serve(proxyRec, proxyReq, spi.ProtocolRequest{Repository: proxy, RelPath: "demo", BaseURL: "https://arka.local"}, rt)
	if proxyRec.Code != http.StatusOK {
		t.Fatalf("proxy cached packument failed: %d", proxyRec.Code)
	}
	if rt.upstreamHit["demo"] != 1 {
		t.Fatalf("expected upstream hit count 1 (cached), got %d", rt.upstreamHit["demo"])
	}

	// Download upstream tarball through group.
	tbReq := httptest.NewRequest(http.MethodGet, "/repository/npm-group/demo/-/demo-1.0.0.tgz", nil)
	tbRec := httptest.NewRecorder()
	d.Serve(tbRec, tbReq, spi.ProtocolRequest{Repository: group, RelPath: "demo/-/demo-1.0.0.tgz", BaseURL: "https://arka.local"}, rt)
	if tbRec.Code != http.StatusOK || tbRec.Body.String() != "upstream-tgz" {
		t.Fatalf("group tarball fetch failed: %d %q", tbRec.Code, tbRec.Body.String())
	}
}

func TestDescriptorAndSnippets(t *testing.T) {
	d := New()
	desc := d.Descriptor()
	if desc.Name != "npm" || desc.DisplayName != "npm" || !desc.Capabilities.Hosted || !desc.Capabilities.Proxy || !desc.Capabilities.Group || !desc.Capabilities.NexusPathCompat {
		t.Fatalf("unexpected descriptor: %+v", desc)
	}
	snippets := d.ClientSnippets("https://arka.example.com", domain.Repository{Name: "npm-hosted", Type: domain.RepoTypeHosted})
	if len(snippets) < 2 {
		t.Fatalf("expected at least 2 snippets, got %d", len(snippets))
	}
	if !strings.Contains(snippets[0].Content, "registry=https://arka.example.com/repository/npm-hosted/") || !strings.Contains(snippets[0].Content, "_authToken") {
		t.Fatalf("unexpected .npmrc snippet: %s", snippets[0].Content)
	}
	if !strings.Contains(snippets[1].Content, "npm publish") {
		t.Fatalf("unexpected publish snippet: %s", snippets[1].Content)
	}
}

func TestPingAndWhoami(t *testing.T) {
	d := New()
	rt := newMockRuntime()
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "npm-hosted", Format: "npm", Type: domain.RepoTypeHosted}

	// GET /-/ping -> 200 OK {}
	pingReq := httptest.NewRequest(http.MethodGet, "/repository/npm-hosted/-/ping", nil)
	pingRec := httptest.NewRecorder()
	d.Serve(pingRec, pingReq, spi.ProtocolRequest{Repository: repo, RelPath: "-/ping"}, rt)
	if pingRec.Code != http.StatusOK || strings.TrimSpace(pingRec.Body.String()) != "{}" {
		t.Fatalf("ping failed: status=%d body=%q", pingRec.Code, pingRec.Body.String())
	}

	// GET /-/whoami unauthenticated -> 401
	anonReq := httptest.NewRequest(http.MethodGet, "/repository/npm-hosted/-/whoami", nil)
	anonRec := httptest.NewRecorder()
	d.Serve(anonRec, anonReq, spi.ProtocolRequest{
		Repository: repo,
		RelPath:    "-/whoami",
		Principal:  domain.AnonymousPrincipal(),
	}, rt)
	if anonRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for anonymous whoami, got %d: %s", anonRec.Code, anonRec.Body.String())
	}

	// GET /-/whoami authenticated -> 200 {"username":"alice"}
	authReq := httptest.NewRequest(http.MethodGet, "/repository/npm-hosted/-/whoami", nil)
	authRec := httptest.NewRecorder()
	d.Serve(authRec, authReq, spi.ProtocolRequest{
		Repository: repo,
		RelPath:    "-/whoami",
		Principal: domain.Principal{
			Username:      "alice",
			Role:          domain.RoleMember,
			Authenticated: true,
			AuthMethod:    "token",
		},
	}, rt)
	if authRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for authenticated whoami, got %d: %s", authRec.Code, authRec.Body.String())
	}
	var whoResp struct {
		Username string `json:"username"`
	}
	if err := json.Unmarshal(authRec.Body.Bytes(), &whoResp); err != nil || whoResp.Username != "alice" {
		t.Fatalf("unexpected whoami body: %q (err=%v)", authRec.Body.String(), err)
	}
}

func TestSearchEndpoint(t *testing.T) {
	d := New()
	rt := newMockRuntime()
	hosted := domain.Repository{ID: domain.NewRepoID(), Name: "npm-hosted", Format: "npm", Type: domain.RepoTypeHosted}
	hosted2 := domain.Repository{ID: domain.NewRepoID(), Name: "npm-extra", Format: "npm", Type: domain.RepoTypeHosted}
	group := domain.Repository{ID: domain.NewRepoID(), Name: "npm-group", Format: "npm", Type: domain.RepoTypeGroup}
	rt.groupMap[group.ID] = []domain.Repository{hosted, hosted2}

	_, _ = d.ImportAsset(context.Background(), rt, hosted, "@acme/ui-kit", "application/json", strings.NewReader(`{
		"name": "@acme/ui-kit",
		"description": "Design system React components",
		"maintainers": [{"username": "acme"}],
		"dist-tags": {"latest": "2.1.0"},
		"versions": {"2.1.0": {"name": "@acme/ui-kit", "version": "2.1.0"}}
	}`), "")
	_, _ = d.ImportAsset(context.Background(), rt, hosted, "lodash", "application/json", strings.NewReader(`{
		"name": "lodash",
		"dist-tags": {"latest": "4.17.21"},
		"versions": {"4.17.21": {"name": "lodash", "version": "4.17.21", "description": "Modular utility library"}}
	}`), "")
	_, _ = d.ImportAsset(context.Background(), rt, hosted2, "acme-cli", "application/json", strings.NewReader(`{
		"name": "acme-cli",
		"description": "CLI toolkit for Acme",
		"dist-tags": {"latest": "1.0.0"},
		"versions": {"1.0.0": {"name": "acme-cli", "version": "1.0.0"}}
	}`), "")

	// Search by text "acme" with size=1 through group -> matches 2 total, returns 1 object (@acme/ui-kit sorted first)
	req := httptest.NewRequest(http.MethodGet, "/repository/npm-group/-/v1/search?text=acme&size=1", nil)
	rec := httptest.NewRecorder()
	d.Serve(rec, req, spi.ProtocolRequest{Repository: group, RelPath: "-/v1/search"}, rt)
	if rec.Code != http.StatusOK {
		t.Fatalf("search failed: %d %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Objects []struct {
			Package struct {
				Name        string          `json:"name"`
				Version     string          `json:"version"`
				Description string          `json:"description"`
				Maintainers json.RawMessage `json:"maintainers"`
			} `json:"package"`
		} `json:"objects"`
		Total int `json:"total"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal search response: %v", err)
	}
	if resp.Total != 2 || len(resp.Objects) != 1 {
		t.Fatalf("expected total=2 len(objects)=1, got total=%d len=%d", resp.Total, len(resp.Objects))
	}
	if resp.Objects[0].Package.Name != "@acme/ui-kit" || resp.Objects[0].Package.Version != "2.1.0" || resp.Objects[0].Package.Description != "Design system React components" {
		t.Fatalf("unexpected first search object: %+v", resp.Objects[0].Package)
	}

	if string(resp.Objects[0].Package.Maintainers) != `[{"username":"acme"}]` {
		t.Fatalf("expected maintainer in npm search output: %s", resp.Objects[0].Package.Maintainers)
	}

	// Search by version-level description "utility" on hosted repo
	req2 := httptest.NewRequest(http.MethodGet, "/repository/npm-hosted/-/v1/search?text=utility", nil)
	rec2 := httptest.NewRecorder()
	d.Serve(rec2, req2, spi.ProtocolRequest{Repository: hosted, RelPath: "-/v1/search"}, rt)
	if rec2.Code != http.StatusOK {
		t.Fatalf("search 2 failed: %d %s", rec2.Code, rec2.Body.String())
	}
	var resp2 npmSearchResponse
	if err := json.Unmarshal(rec2.Body.Bytes(), &resp2); err != nil {
		t.Fatalf("unmarshal search 2: %v", err)
	}
	if resp2.Total != 1 || len(resp2.Objects) != 1 || resp2.Objects[0].Package.Name != "lodash" || resp2.Objects[0].Package.Description != "Modular utility library" {
		t.Fatalf("unexpected search 2 result: %+v", resp2)
	}
	if maintainers := resp2.Objects[0].Package.Maintainers; maintainers == nil || len(maintainers) != 0 {
		t.Fatalf("expected empty maintainers array for npm search, got %#v", maintainers)
	}
}

func TestDistTagsCRUD(t *testing.T) {
	d := New()
	rt := newMockRuntime()
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "npm-hosted", Format: "npm", Type: domain.RepoTypeHosted}
	proxy := domain.Repository{ID: domain.NewRepoID(), Name: "npm-proxy", Format: "npm", Type: domain.RepoTypeProxy}

	pack := `{
		"name": "@acme/pkg",
		"dist-tags": {"latest": "1.0.0"},
		"versions": {
			"1.0.0": {"name": "@acme/pkg", "version": "1.0.0"},
			"1.1.0-beta.1": {"name": "@acme/pkg", "version": "1.1.0-beta.1"}
		}
	}`
	_, _ = d.ImportAsset(context.Background(), rt, repo, "@acme/pkg", "application/json", strings.NewReader(pack), "")

	// 1. GET dist-tags (scoped encoded path)
	getReq := httptest.NewRequest(http.MethodGet, "/repository/npm-hosted/-/package/@acme%2fpkg/dist-tags", nil)
	getRec := httptest.NewRecorder()
	d.Serve(getRec, getReq, spi.ProtocolRequest{Repository: repo, RelPath: "-/package/@acme%2fpkg/dist-tags"}, rt)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET dist-tags failed: %d %s", getRec.Code, getRec.Body.String())
	}
	var tags map[string]string
	if err := json.Unmarshal(getRec.Body.Bytes(), &tags); err != nil || tags["latest"] != "1.0.0" {
		t.Fatalf("unexpected dist-tags: %v (err=%v)", tags, err)
	}

	// 2. PUT dist-tags/beta with valid version "1.1.0-beta.1"
	putReq := httptest.NewRequest(http.MethodPut, "/repository/npm-hosted/-/package/@acme%2fpkg/dist-tags/beta", strings.NewReader(`"1.1.0-beta.1"`))
	putRec := httptest.NewRecorder()
	d.Serve(putRec, putReq, spi.ProtocolRequest{Repository: repo, RelPath: "-/package/@acme%2fpkg/dist-tags/beta"}, rt)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT dist-tags/beta failed: %d %s", putRec.Code, putRec.Body.String())
	}

	// Verify GET reflects beta tag
	getRec2 := httptest.NewRecorder()
	d.Serve(getRec2, getReq, spi.ProtocolRequest{Repository: repo, RelPath: "-/package/@acme%2fpkg/dist-tags"}, rt)
	tags = nil
	_ = json.Unmarshal(getRec2.Body.Bytes(), &tags)
	if tags["latest"] != "1.0.0" || tags["beta"] != "1.1.0-beta.1" {
		t.Fatalf("expected latest and beta dist-tags, got %v", tags)
	}

	// 3. PUT dist-tags/canary with non-existent version -> 400
	badPutReq := httptest.NewRequest(http.MethodPut, "/repository/npm-hosted/-/package/@acme%2fpkg/dist-tags/canary", strings.NewReader(`"9.9.9"`))
	badPutRec := httptest.NewRecorder()
	d.Serve(badPutRec, badPutReq, spi.ProtocolRequest{Repository: repo, RelPath: "-/package/@acme%2fpkg/dist-tags/canary"}, rt)
	if badPutRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-existent version, got %d: %s", badPutRec.Code, badPutRec.Body.String())
	}

	// 4. PUT on non-hosted repo -> 405
	proxyPutReq := httptest.NewRequest(http.MethodPut, "/repository/npm-proxy/-/package/@acme%2fpkg/dist-tags/beta", strings.NewReader(`"1.1.0-beta.1"`))
	proxyPutRec := httptest.NewRecorder()
	d.Serve(proxyPutRec, proxyPutReq, spi.ProtocolRequest{Repository: proxy, RelPath: "-/package/@acme%2fpkg/dist-tags/beta"}, rt)
	if proxyPutRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for PUT dist-tag on proxy repo, got %d", proxyPutRec.Code)
	}

	// 5. PUT enforces PermWrite
	rt.authErr = domain.Forbidden("write denied")
	unauthPutRec := httptest.NewRecorder()
	d.Serve(unauthPutRec, putReq, spi.ProtocolRequest{Repository: repo, RelPath: "-/package/@acme%2fpkg/dist-tags/beta"}, rt)
	if unauthPutRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when write denied, got %d", unauthPutRec.Code)
	}
	rt.authErr = nil

	// 6. DELETE dist-tags/latest forbidden while versions/tags exist -> 400
	delLatestReq := httptest.NewRequest(http.MethodDelete, "/repository/npm-hosted/-/package/@acme%2fpkg/dist-tags/latest", nil)
	delLatestRec := httptest.NewRecorder()
	d.Serve(delLatestRec, delLatestReq, spi.ProtocolRequest{Repository: repo, RelPath: "-/package/@acme%2fpkg/dist-tags/latest"}, rt)
	if delLatestRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when deleting latest dist-tag, got %d: %s", delLatestRec.Code, delLatestRec.Body.String())
	}

	// 7. DELETE dist-tags/beta succeeds and removes beta tag from stored packument
	delBetaReq := httptest.NewRequest(http.MethodDelete, "/repository/npm-hosted/-/package/@acme%2fpkg/dist-tags/beta", nil)
	delBetaRec := httptest.NewRecorder()
	d.Serve(delBetaRec, delBetaReq, spi.ProtocolRequest{Repository: repo, RelPath: "-/package/@acme%2fpkg/dist-tags/beta"}, rt)
	if delBetaRec.Code != http.StatusOK {
		t.Fatalf("DELETE dist-tags/beta failed: %d %s", delBetaRec.Code, delBetaRec.Body.String())
	}

	getRec3 := httptest.NewRecorder()
	d.Serve(getRec3, getReq, spi.ProtocolRequest{Repository: repo, RelPath: "-/package/@acme%2fpkg/dist-tags"}, rt)
	tags = nil
	_ = json.Unmarshal(getRec3.Body.Bytes(), &tags)
	if _, stillHasBeta := tags["beta"]; stillHasBeta || tags["latest"] != "1.0.0" {
		t.Fatalf("expected beta removed and latest kept, got %v", tags)
	}
}

type npmDownloadRuntime struct {
	*mockRuntime
	optedIn bool
}

func (rt *npmDownloadRuntime) ServeAsset(w http.ResponseWriter, req *http.Request, repo domain.Repository, path string, opts spi.ServeAssetOptions) error {
	rt.optedIn = opts.AllowPresignRedirect
	return spi.ServeAsset(w, req, rt.mockRuntime, repo, path, opts)
}

func TestTarballDownloadUsesSHA1ValidatorAndAllowsPresign(t *testing.T) {
	rt := &npmDownloadRuntime{mockRuntime: newMockRuntime()}
	repo := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeHosted}
	const path = "demo/-/demo-1.0.0.tgz"
	asset, err := rt.PutAsset(context.Background(), spi.PutAssetRequest{Repository: repo, RelPath: path, Body: strings.NewReader("abcdef")})
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		header, value string
		status        int
		body          string
	}{
		{"If-None-Match", `W/"` + asset.SHA1 + `"`, http.StatusNotModified, ""},
		{"Range", "bytes=1-3", http.StatusPartialContent, "bcd"},
		{"Range", "bytes=6-", http.StatusRequestedRangeNotSatisfiable, `{"error":"requested range not satisfiable"}`},
	} {
		req := httptest.NewRequest(http.MethodGet, "/"+path, nil)
		req.Header.Set(tt.header, tt.value)
		rec := httptest.NewRecorder()
		New().Serve(rec, req, spi.ProtocolRequest{Repository: repo, RelPath: path}, rt)
		if rec.Code != tt.status || rec.Body.String() != tt.body || !rt.optedIn ||
			rec.Header().Get("ETag") != `"`+asset.SHA1+`"` {
			t.Fatalf("status = %d, body = %q, headers = %v, presign = %v", rec.Code, rec.Body.String(), rec.Header(), rt.optedIn)
		}
	}
}

func TestReindexPreservesImportedNumericLabelsOnly(t *testing.T) {
	for _, v := range []string{"1.0.0-rc.001", "01.2.3", "1.0.0-rc.000+build"} {
		if !reindexableVersion(v, "migration") || reindexableVersion(v, "upload") {
			t.Errorf("version scope: %s", v)
		}
	}
	for _, v := range []string{"../1.0.0", "01.2.3-", "01.2.3+", "1..2", "1.0.0-.."} {
		if reindexableVersion(v, "migration") {
			t.Errorf("accepted invalid label %s", v)
		}
	}
}
