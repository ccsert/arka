package conan

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type storedObject struct {
	asset domain.Asset
	coord *spi.Coordinate
	data  []byte
}

type mockRuntime struct {
	mu       sync.RWMutex
	assets   map[domain.RepoID]map[string]storedObject
	groupMap map[domain.RepoID][]domain.Repository
	upstream map[string]func() (*spi.UpstreamResponse, error)
	clock    time.Time
}

func newMockRuntime() *mockRuntime {
	return &mockRuntime{
		assets:   make(map[domain.RepoID]map[string]storedObject),
		groupMap: make(map[domain.RepoID][]domain.Repository),
		upstream: make(map[string]func() (*spi.UpstreamResponse, error)),
		clock:    time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC),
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
	if req.ExpectedSHA256 != "" && !strings.EqualFold(req.ExpectedSHA256, hex256) {
		return domain.Asset{}, domain.ChecksumMismatch("sha256 mismatch")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.clock = m.clock.Add(time.Second)
	now := m.clock
	asset := domain.Asset{
		ID:          domain.NewAssetID(),
		RepoID:      req.Repository.ID,
		Path:        req.RelPath,
		ContentType: req.ContentType,
		SizeBytes:   int64(len(data)),
		SHA256:      hex256,
		SHA1:        hex.EncodeToString(s1[:]),
		MD5:         hex.EncodeToString(sm[:]),
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if m.assets[req.Repository.ID] == nil {
		m.assets[req.Repository.ID] = make(map[string]storedObject)
	}
	m.assets[req.Repository.ID][req.RelPath] = storedObject{asset: asset, coord: req.Coordinate, data: data}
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
	delete(m.assets[repo.ID], relPath)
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
	for _, a := range assets {
		if err := visit(a); err != nil {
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
	m.mu.RLock()
	fn, ok := m.upstream[relPath]
	m.mu.RUnlock()
	if !ok {
		return &spi.UpstreamResponse{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(""))}, nil
	}
	return fn()
}

func (m *mockRuntime) FetchUpstreamWithOptions(ctx context.Context, repo domain.Repository, relPath string, _ spi.UpstreamFetchOptions) (*spi.UpstreamResponse, error) {
	return m.FetchUpstream(ctx, repo, relPath)
}

func (m *mockRuntime) Authorize(_ context.Context, _ domain.Principal, _ domain.Repository, _ domain.Permission) error {
	return nil
}

func (m *mockRuntime) PublishEvent(_ context.Context, _ spi.Event) {}

func TestParsePathValidation(t *testing.T) {
	d := New()

	clean, coord, err := d.ParsePath("v2/conans/zlib/1.3.1/acme/stable/revisions/rrev1/files/conanfile.py")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if clean != "conans/zlib/1.3.1/acme/stable/revisions/rrev1/files/conanfile.py" {
		t.Fatalf("unexpected clean path: %q", clean)
	}
	if coord == nil || coord.Namespace != "acme/stable" || coord.Name != "zlib" || coord.Version != "1.3.1" {
		t.Fatalf("unexpected coord: %+v", coord)
	}

	// Package file path
	pkgClean, pkgCoord, err := d.ParsePath("v2/conans/zlib/1.3.1/_/_/revisions/rrev1/packages/pkg123/revisions/prev1/files/conan_package.tgz")
	if err != nil || pkgClean != "conans/zlib/1.3.1/_/_/revisions/rrev1/packages/pkg123/revisions/prev1/files/conan_package.tgz" || pkgCoord == nil || pkgCoord.Namespace != "_/_" {
		t.Fatalf("unexpected pkg parse: clean=%q coord=%+v err=%v", pkgClean, pkgCoord, err)
	}

	// Reject traversal & invalid routes
	for _, bad := range []string{"", "v2/conans/../evil", "v2/conans/zlib/1.3.1", "v3/ping", "v2\\ping"} {
		if _, _, err := d.ParsePath(bad); err == nil {
			t.Errorf("expected ParsePath(%q) to fail", bad)
		}
	}
}

type sessionRuntime struct {
	*mockRuntime
}

func (sessionRuntime) IssueProtocolSession(_ context.Context, p domain.Principal) (string, error) {
	if !p.Authenticated || p.Username != "alice" {
		return "", domain.Unauthorized("unexpected principal")
	}
	return "arka1.test-session", nil
}

func TestPingAndAuthEndpoints(t *testing.T) {
	d := New()
	rt := sessionRuntime{newMockRuntime()}
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "conan-hosted", Format: "conan", Type: domain.RepoTypeHosted}

	for _, pingPath := range []string{"v1/ping", "v2/ping"} {
		rec := httptest.NewRecorder()
		d.Serve(rec, httptest.NewRequest(http.MethodGet, "/repository/conan-hosted/"+pingPath, nil), spi.ProtocolRequest{Repository: repo, RelPath: pingPath}, rt)
		if rec.Code != http.StatusOK || rec.Header().Get("X-Conan-Server-Capabilities") != "revisions" {
			t.Fatalf("%s failed: status=%d cap=%q", pingPath, rec.Code, rec.Header().Get("X-Conan-Server-Capabilities"))
		}
	}

	// Unauthenticated -> 401 + Basic challenge
	for _, authPath := range []string{"v2/users/authenticate", "v2/users/check_credentials"} {
		rec := httptest.NewRecorder()
		d.Serve(rec, httptest.NewRequest(http.MethodGet, "/repository/conan-hosted/"+authPath, nil), spi.ProtocolRequest{
			Repository: repo,
			RelPath:    authPath,
			Principal:  domain.AnonymousPrincipal(),
		}, rt)
		if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Header().Get("WWW-Authenticate"), "Basic") {
			t.Fatalf("expected 401 Basic on %s, got %d header=%q", authPath, rec.Code, rec.Header().Get("WWW-Authenticate"))
		}
	}

	authed := domain.Principal{Username: "alice", Role: domain.RoleMember, Authenticated: true, AuthMethod: "basic"}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/repository/conan-hosted/v2/users/authenticate", nil)
	req.SetBasicAuth("alice", "valid-password")
	d.Serve(rec, req, spi.ProtocolRequest{
		Repository: repo,
		RelPath:    "v2/users/authenticate",
		Principal:  authed,
	}, rt)
	if rec.Code != http.StatusOK || rec.Body.String() != "arka1.test-session" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected an uncached Conan session, got %d %q", rec.Code, rec.Body.String())
	}

	req.Header.Set("Authorization", "Bearer arka1.test-session")
	rec = httptest.NewRecorder()
	d.Serve(rec, req, spi.ProtocolRequest{Repository: repo, RelPath: "v2/users/authenticate", Principal: authed}, rt)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when exchanging a session, got %d", rec.Code)
	}
}

func TestRecipePackageRevisionsFilesAndSearch(t *testing.T) {
	d := New()
	rt := newMockRuntime()
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "conan-hosted", Format: "conan", Type: domain.RepoTypeHosted}

	putFile := func(relPath, content string) {
		t.Helper()
		rec := httptest.NewRecorder()
		d.Serve(rec, httptest.NewRequest(http.MethodPut, "/repository/conan-hosted/"+relPath, strings.NewReader(content)), spi.ProtocolRequest{
			Repository: repo,
			RelPath:    relPath,
		}, rt)
		if rec.Code != http.StatusCreated {
			t.Fatalf("PUT %s failed: %d %s", relPath, rec.Code, rec.Body.String())
		}
	}

	// Upload two recipe revisions and one package revision
	putFile("v2/conans/fmt/10.2.1/acme/stable/revisions/rrev1/files/conanfile.py", "class FmtConan: pass")
	putFile("v2/conans/fmt/10.2.1/acme/stable/revisions/rrev1/files/conanmanifest.txt", "123456")
	putFile("v2/conans/fmt/10.2.1/acme/stable/revisions/rrev2/files/conanfile.py", "class FmtConanV2: pass")
	putFile("v2/conans/fmt/10.2.1/acme/stable/revisions/rrev2/packages/pkg01/revisions/prev1/files/conan_package.tgz", "pkg-bytes")
	putFile("v2/conans/fmt/10.2.1/acme/stable/revisions/rrev2/packages/pkg01/revisions/prev2/files/conan_package.tgz", "pkg-bytes-v2")
	putFile("v2/conans/zlib/1.3.1/_/_/revisions/zrev1/files/conanfile.py", "class Zlib: pass")

	// Recipe revisions (newest first: rrev2 then rrev1)
	revRec := httptest.NewRecorder()
	d.Serve(revRec, httptest.NewRequest(http.MethodGet, "/repository/conan-hosted/v2/conans/fmt/10.2.1/acme/stable/revisions", nil), spi.ProtocolRequest{
		Repository: repo,
		RelPath:    "v2/conans/fmt/10.2.1/acme/stable/revisions",
	}, rt)
	if revRec.Code != http.StatusOK {
		t.Fatalf("GET recipe revisions failed: %d %s", revRec.Code, revRec.Body.String())
	}
	var revsResp revisionsResponse
	if err := json.Unmarshal(revRec.Body.Bytes(), &revsResp); err != nil {
		t.Fatalf("decode revisions: %v", err)
	}
	if revsResp.Reference != "fmt/10.2.1@acme/stable" || len(revsResp.Revisions) != 2 || revsResp.Revisions[0].Revision != "rrev2" {
		t.Fatalf("unexpected recipe revisions: %+v", revsResp)
	}

	// Recipe latest -> rrev2
	latRec := httptest.NewRecorder()
	d.Serve(latRec, httptest.NewRequest(http.MethodGet, "/repository/conan-hosted/v2/conans/fmt/10.2.1/acme/stable/latest", nil), spi.ProtocolRequest{
		Repository: repo,
		RelPath:    "v2/conans/fmt/10.2.1/acme/stable/latest",
	}, rt)
	var latItem revisionItem
	if err := json.Unmarshal(latRec.Body.Bytes(), &latItem); err != nil || latItem.Revision != "rrev2" {
		t.Fatalf("unexpected latest recipe rev: %d %s", latRec.Code, latRec.Body.String())
	}

	// Recipe files list for rrev1
	filesRec := httptest.NewRecorder()
	d.Serve(filesRec, httptest.NewRequest(http.MethodGet, "/repository/conan-hosted/v2/conans/fmt/10.2.1/acme/stable/revisions/rrev1/files", nil), spi.ProtocolRequest{
		Repository: repo,
		RelPath:    "v2/conans/fmt/10.2.1/acme/stable/revisions/rrev1/files",
	}, rt)
	var fl filesListResponse
	if err := json.Unmarshal(filesRec.Body.Bytes(), &fl); err != nil || len(fl.Files) != 2 {
		t.Fatalf("unexpected recipe files list: %d %s", filesRec.Code, filesRec.Body.String())
	}
	if _, ok := fl.Files["conanfile.py"]; !ok {
		t.Fatalf("missing conanfile.py in %+v", fl.Files)
	}

	// Package revisions & latest & files
	pkgRevRec := httptest.NewRecorder()
	d.Serve(pkgRevRec, httptest.NewRequest(http.MethodGet, "/repository/conan-hosted/v2/conans/fmt/10.2.1/acme/stable/revisions/rrev2/packages/pkg01/revisions", nil), spi.ProtocolRequest{
		Repository: repo,
		RelPath:    "v2/conans/fmt/10.2.1/acme/stable/revisions/rrev2/packages/pkg01/revisions",
	}, rt)
	var pkgRevs revisionsResponse
	if err := json.Unmarshal(pkgRevRec.Body.Bytes(), &pkgRevs); err != nil || len(pkgRevs.Revisions) != 2 || pkgRevs.Revisions[0].Revision != "prev2" {
		t.Fatalf("unexpected pkg revisions: %d %s", pkgRevRec.Code, pkgRevRec.Body.String())
	}

	pkgLatRec := httptest.NewRecorder()
	d.Serve(pkgLatRec, httptest.NewRequest(http.MethodGet, "/repository/conan-hosted/v2/conans/fmt/10.2.1/acme/stable/revisions/rrev2/packages/pkg01/latest", nil), spi.ProtocolRequest{
		Repository: repo,
		RelPath:    "v2/conans/fmt/10.2.1/acme/stable/revisions/rrev2/packages/pkg01/latest",
	}, rt)
	var pkgLat revisionItem
	if err := json.Unmarshal(pkgLatRec.Body.Bytes(), &pkgLat); err != nil || pkgLat.Revision != "prev2" {
		t.Fatalf("unexpected pkg latest: %d %s", pkgLatRec.Code, pkgLatRec.Body.String())
	}

	// Download package file
	dlRec := httptest.NewRecorder()
	d.Serve(dlRec, httptest.NewRequest(http.MethodGet, "/repository/conan-hosted/v2/conans/fmt/10.2.1/acme/stable/revisions/rrev2/packages/pkg01/revisions/prev2/files/conan_package.tgz", nil), spi.ProtocolRequest{
		Repository: repo,
		RelPath:    "v2/conans/fmt/10.2.1/acme/stable/revisions/rrev2/packages/pkg01/revisions/prev2/files/conan_package.tgz",
	}, rt)
	if dlRec.Code != http.StatusOK || dlRec.Body.String() != "pkg-bytes-v2" {
		t.Fatalf("package file download failed: %d %q", dlRec.Code, dlRec.Body.String())
	}

	// Search with query filter
	sRec := httptest.NewRecorder()
	d.Serve(sRec, httptest.NewRequest(http.MethodGet, "/repository/conan-hosted/v2/conans/search?q=fmt/*", nil), spi.ProtocolRequest{
		Repository: repo,
		RelPath:    "v2/conans/search",
	}, rt)
	var sr searchResponse
	if err := json.Unmarshal(sRec.Body.Bytes(), &sr); err != nil || len(sr.Results) != 1 || sr.Results[0] != "fmt/10.2.1@acme/stable" {
		t.Fatalf("unexpected search results: %d %s", sRec.Code, sRec.Body.String())
	}
}

func TestProxyAndGroupResolution(t *testing.T) {
	d := New()
	rt := newMockRuntime()

	hosted := domain.Repository{ID: domain.NewRepoID(), Name: "conan-hosted", Format: "conan", Type: domain.RepoTypeHosted}
	proxy := domain.Repository{ID: domain.NewRepoID(), Name: "conan-proxy", Format: "conan", Type: domain.RepoTypeProxy}
	group := domain.Repository{ID: domain.NewRepoID(), Name: "conan-group", Format: "conan", Type: domain.RepoTypeGroup}
	rt.groupMap[group.ID] = []domain.Repository{hosted, proxy}

	// Hosted has localpkg
	_, err := d.ImportAsset(context.Background(), rt, hosted, "v2/conans/localpkg/1.0.0/acme/stable/revisions/revA/files/conanfile.py", "", strings.NewReader("local"), "")
	if err != nil {
		t.Fatalf("import hosted: %v", err)
	}

	// Proxy upstream has boost
	rt.upstream["v2/conans/search"] = func() (*spi.UpstreamResponse, error) {
		return &spi.UpstreamResponse{StatusCode: http.StatusOK, ContentType: "application/json", Body: io.NopCloser(strings.NewReader(`{"results":["boost/1.85.0@_/_"]}`))}, nil
	}
	rt.upstream["v2/conans/boost/1.85.0/_/_/revisions/brev1/files/conanfile.py"] = func() (*spi.UpstreamResponse, error) {
		return &spi.UpstreamResponse{StatusCode: http.StatusOK, ContentType: "text/plain", Body: io.NopCloser(strings.NewReader("upstream-boost"))}, nil
	}

	// Group search merges hosted + proxy
	sRec := httptest.NewRecorder()
	d.Serve(sRec, httptest.NewRequest(http.MethodGet, "/repository/conan-group/v2/conans/search", nil), spi.ProtocolRequest{Repository: group, RelPath: "v2/conans/search"}, rt)
	var sr searchResponse
	if err := json.Unmarshal(sRec.Body.Bytes(), &sr); err != nil || len(sr.Results) != 2 {
		t.Fatalf("expected 2 group search results, got %d %s", sRec.Code, sRec.Body.String())
	}

	// Group file download pulls from proxy and caches it
	dlRec := httptest.NewRecorder()
	d.Serve(dlRec, httptest.NewRequest(http.MethodGet, "/repository/conan-group/v2/conans/boost/1.85.0/_/_/revisions/brev1/files/conanfile.py", nil), spi.ProtocolRequest{
		Repository: group,
		RelPath:    "v2/conans/boost/1.85.0/_/_/revisions/brev1/files/conanfile.py",
	}, rt)
	if dlRec.Code != http.StatusOK || dlRec.Body.String() != "upstream-boost" {
		t.Fatalf("group proxy download failed: %d %q", dlRec.Code, dlRec.Body.String())
	}
	if _, ok := rt.assets[proxy.ID]["conans/boost/1.85.0/_/_/revisions/brev1/files/conanfile.py"]; !ok {
		t.Fatal("expected proxy cache to store conanfile.py")
	}
}

func TestDescriptorAndSnippets(t *testing.T) {
	d := New()
	desc := d.Descriptor()
	if desc.Name != "conan" || desc.DisplayName != "Conan v2 (C/C++)" || !desc.Capabilities.Hosted || !desc.Capabilities.Proxy || !desc.Capabilities.Group || !desc.Capabilities.NexusPathCompat {
		t.Fatalf("unexpected descriptor: %+v", desc)
	}
	snippets := d.ClientSnippets("https://arka.example.com", domain.Repository{Name: "conan-hosted", Type: domain.RepoTypeHosted})
	if len(snippets) < 2 || !strings.Contains(snippets[0].Content, "conan remote add") || !strings.Contains(snippets[0].Content, "conan remote login") || !strings.Contains(snippets[1].Content, "conan upload") {
		t.Fatalf("unexpected snippets: %+v", snippets)
	}
}
