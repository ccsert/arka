package golang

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
}

func newMockRuntime() *mockRuntime {
	return &mockRuntime{
		assets:   make(map[domain.RepoID]map[string]storedObject),
		groupMap: make(map[domain.RepoID][]domain.Repository),
		upstream: make(map[string]func() (*spi.UpstreamResponse, error)),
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
	now := time.Now().UTC()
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
	m.mu.Lock()
	defer m.mu.Unlock()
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

func (m *mockRuntime) Authorize(_ context.Context, _ domain.Principal, _ domain.Repository, _ domain.Permission) error {
	return nil
}

func (m *mockRuntime) PublishEvent(_ context.Context, _ spi.Event) {}

func TestCaseEncodingAndParsePath(t *testing.T) {
	d := New()

	clean, coord, err := d.ParsePath("github.com/!azure/go-!autorest/@v/v1.2.3.zip")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if clean != "github.com/!azure/go-!autorest/@v/v1.2.3.zip" {
		t.Fatalf("unexpected clean path: %q", clean)
	}
	if coord == nil || coord.Namespace != "github.com/Azure/go-Autorest" || coord.Name != "go-Autorest" || coord.Version != "v1.2.3" {
		t.Fatalf("unexpected coordinate: %+v", coord)
	}

	// Valid @v/list and @latest
	if c, coord, err := d.ParsePath("github.com/acme/demo/@v/list"); err != nil || c != "github.com/acme/demo/@v/list" || coord != nil {
		t.Fatalf("unexpected list parse: c=%q coord=%+v err=%v", c, coord, err)
	}
	if c, coord, err := d.ParsePath("github.com/acme/demo/@latest"); err != nil || c != "github.com/acme/demo/@latest" || coord != nil {
		t.Fatalf("unexpected latest parse: c=%q coord=%+v err=%v", c, coord, err)
	}

	// Invalid paths
	invalidPaths := []string{
		"",
		"github.com/Azure/demo/@v/v1.0.0.zip",  // unescaped uppercase
		"github.com/!1zure/demo/@v/v1.0.0.zip", // invalid ! escape
		"github.com/acme!/demo/@v/v1.0.0.zip",  // trailing ! in segment (next is '/')
		"github.com/../secret/@v/v1.0.0.zip",   // traversal
		"github.com/acme/demo/@v/v1.0.0.tar",   // unsupported extension
		"github.com/acme/demo/random",          // not a GOPROXY route
		"github.com\\acme\\demo/@v/list",       // backslash
	}
	for _, p := range invalidPaths {
		if _, _, err := d.ParsePath(p); err == nil {
			t.Errorf("expected ParsePath(%q) to fail", p)
		}
	}
}

func TestHostedPublishSynthesizeListLatestAndDownload(t *testing.T) {
	d := New()
	rt := newMockRuntime()
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "go-hosted", Format: "go", Type: domain.RepoTypeHosted}

	putFile := func(relPath, content string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPut, "/repository/go-hosted/"+relPath, strings.NewReader(content))
		rec := httptest.NewRecorder()
		d.Serve(rec, req, spi.ProtocolRequest{Repository: repo, RelPath: relPath, BaseURL: "https://arka.local"}, rt)
		if rec.Code != http.StatusCreated {
			t.Fatalf("PUT %s failed: %d %s", relPath, rec.Code, rec.Body.String())
		}
	}

	putFile("github.com/!acme/lib/@v/v1.2.0.info", `{"Version":"v1.2.0","Time":"2026-01-01T00:00:00Z"}`)
	putFile("github.com/!acme/lib/@v/v1.2.0.mod", "module github.com/Acme/lib\n\ngo 1.24\n")
	putFile("github.com/!acme/lib/@v/v1.2.0.zip", "PK-zip-1.2.0")

	putFile("github.com/!acme/lib/@v/v1.10.0.info", `{"Version":"v1.10.0","Time":"2026-02-01T00:00:00Z"}`)
	putFile("github.com/!acme/lib/@v/v1.10.0.zip", "PK-zip-1.10.0")

	putFile("github.com/!acme/lib/@v/v2.0.0-alpha.1.info", `{"Version":"v2.0.0-alpha.1","Time":"2026-03-01T00:00:00Z"}`)

	// Verify coordinate stored on asset
	obj := rt.assets[repo.ID]["github.com/!acme/lib/@v/v1.2.0.zip"]
	if obj.coord == nil || obj.coord.Namespace != "github.com/Acme/lib" || obj.coord.Name != "lib" || obj.coord.Version != "v1.2.0" {
		t.Fatalf("unexpected coordinate: %+v", obj.coord)
	}

	// GET /@v/list should dynamically synthesize sorted semver versions
	listReq := httptest.NewRequest(http.MethodGet, "/repository/go-hosted/github.com/!acme/lib/@v/list", nil)
	listRec := httptest.NewRecorder()
	d.Serve(listRec, listReq, spi.ProtocolRequest{Repository: repo, RelPath: "github.com/!acme/lib/@v/list"}, rt)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET list failed: %d %s", listRec.Code, listRec.Body.String())
	}
	wantList := "v1.2.0\nv1.10.0\nv2.0.0-alpha.1\n"
	if listRec.Body.String() != wantList {
		t.Fatalf("list mismatch:\ngot:  %q\nwant: %q", listRec.Body.String(), wantList)
	}

	// GET /@latest should pick newest stable version (v1.10.0 over v2.0.0-alpha.1)
	latReq := httptest.NewRequest(http.MethodGet, "/repository/go-hosted/github.com/!acme/lib/@latest", nil)
	latRec := httptest.NewRecorder()
	d.Serve(latRec, latReq, spi.ProtocolRequest{Repository: repo, RelPath: "github.com/!acme/lib/@latest"}, rt)
	if latRec.Code != http.StatusOK {
		t.Fatalf("GET latest failed: %d %s", latRec.Code, latRec.Body.String())
	}
	var info versionInfo
	if err := json.Unmarshal(latRec.Body.Bytes(), &info); err != nil || info.Version != "v1.10.0" {
		t.Fatalf("expected latest v1.10.0, got: %s (err=%v)", latRec.Body.String(), err)
	}

	// GET .zip and HEAD .mod
	zipReq := httptest.NewRequest(http.MethodGet, "/repository/go-hosted/github.com/!acme/lib/@v/v1.2.0.zip", nil)
	zipRec := httptest.NewRecorder()
	d.Serve(zipRec, zipReq, spi.ProtocolRequest{Repository: repo, RelPath: "github.com/!acme/lib/@v/v1.2.0.zip"}, rt)
	if zipRec.Code != http.StatusOK || zipRec.Body.String() != "PK-zip-1.2.0" {
		t.Fatalf("zip download failed: %d %q", zipRec.Code, zipRec.Body.String())
	}

	headReq := httptest.NewRequest(http.MethodHead, "/repository/go-hosted/github.com/!acme/lib/@v/v1.2.0.mod", nil)
	headRec := httptest.NewRecorder()
	d.Serve(headRec, headReq, spi.ProtocolRequest{Repository: repo, RelPath: "github.com/!acme/lib/@v/v1.2.0.mod"}, rt)
	if headRec.Code != http.StatusOK || headRec.Body.Len() != 0 {
		t.Fatalf("HEAD mod failed: %d body=%d", headRec.Code, headRec.Body.Len())
	}
}

func TestProxyAndGroupAggregation(t *testing.T) {
	d := New()
	rt := newMockRuntime()

	hosted := domain.Repository{ID: domain.NewRepoID(), Name: "go-hosted", Format: "go", Type: domain.RepoTypeHosted}
	proxy := domain.Repository{ID: domain.NewRepoID(), Name: "go-proxy", Format: "go", Type: domain.RepoTypeProxy}
	group := domain.Repository{ID: domain.NewRepoID(), Name: "go-group", Format: "go", Type: domain.RepoTypeGroup}
	rt.groupMap[group.ID] = []domain.Repository{hosted, proxy}

	// Hosted has v1.1.0
	_, err := d.ImportAsset(context.Background(), rt, hosted, "example.com/mod/@v/v1.1.0.info", "", strings.NewReader(`{"Version":"v1.1.0","Time":"2026-01-10T00:00:00Z"}`), "")
	if err != nil {
		t.Fatalf("import hosted: %v", err)
	}

	// Proxy upstream has v1.0.0 and v1.2.0
	rt.upstream["example.com/mod/@v/list"] = func() (*spi.UpstreamResponse, error) {
		return &spi.UpstreamResponse{
			StatusCode:  http.StatusOK,
			ContentType: "text/plain",
			Body:        io.NopCloser(strings.NewReader("v1.0.0\nv1.2.0\n")),
		}, nil
	}
	rt.upstream["example.com/mod/@v/v1.2.0.mod"] = func() (*spi.UpstreamResponse, error) {
		return &spi.UpstreamResponse{
			StatusCode:  http.StatusOK,
			ContentType: "text/plain",
			Body:        io.NopCloser(strings.NewReader("module example.com/mod\n")),
		}, nil
	}
	rt.upstream["example.com/mod/@latest"] = func() (*spi.UpstreamResponse, error) {
		return &spi.UpstreamResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/json",
			Body:        io.NopCloser(strings.NewReader(`{"Version":"v1.2.0","Time":"2026-02-01T00:00:00Z"}`)),
		}, nil
	}

	// Group aggregates /@v/list across hosted + proxy
	listReq := httptest.NewRequest(http.MethodGet, "/repository/go-group/example.com/mod/@v/list", nil)
	listRec := httptest.NewRecorder()
	d.Serve(listRec, listReq, spi.ProtocolRequest{Repository: group, RelPath: "example.com/mod/@v/list"}, rt)
	if listRec.Code != http.StatusOK || listRec.Body.String() != "v1.0.0\nv1.1.0\nv1.2.0\n" {
		t.Fatalf("unexpected group list: %d %q", listRec.Code, listRec.Body.String())
	}

	// Group first-hit resolves .mod from proxy and caches it
	modReq := httptest.NewRequest(http.MethodGet, "/repository/go-group/example.com/mod/@v/v1.2.0.mod", nil)
	modRec := httptest.NewRecorder()
	d.Serve(modRec, modReq, spi.ProtocolRequest{Repository: group, RelPath: "example.com/mod/@v/v1.2.0.mod"}, rt)
	if modRec.Code != http.StatusOK || modRec.Body.String() != "module example.com/mod\n" {
		t.Fatalf("unexpected group mod download: %d %q", modRec.Code, modRec.Body.String())
	}
	if _, ok := rt.assets[proxy.ID]["example.com/mod/@v/v1.2.0.mod"]; !ok {
		t.Fatal("expected proxy cache to store fetched .mod file")
	}

	// Group /@latest picks v1.2.0
	latReq := httptest.NewRequest(http.MethodGet, "/repository/go-group/example.com/mod/@latest", nil)
	latRec := httptest.NewRecorder()
	d.Serve(latRec, latReq, spi.ProtocolRequest{Repository: group, RelPath: "example.com/mod/@latest"}, rt)
	if latRec.Code != http.StatusOK || !strings.Contains(latRec.Body.String(), `"v1.2.0"`) {
		t.Fatalf("unexpected group latest: %d %q", latRec.Code, latRec.Body.String())
	}
}

func TestDescriptorAndSnippets(t *testing.T) {
	d := New()
	desc := d.Descriptor()
	if desc.Name != "go" || desc.DisplayName != "Go Modules" || !desc.Capabilities.Hosted || !desc.Capabilities.Proxy || !desc.Capabilities.Group || !desc.Capabilities.NexusPathCompat {
		t.Fatalf("unexpected descriptor: %+v", desc)
	}
	snippets := d.ClientSnippets("https://arka.example.com", domain.Repository{Name: "go-group", Type: domain.RepoTypeGroup})
	if len(snippets) == 0 || !strings.Contains(snippets[0].Content, "GOPROXY=https://arka.example.com/repository/go-group,direct") || !strings.Contains(snippets[0].Content, "go env -w GOPROXY=") {
		t.Fatalf("unexpected snippets: %+v", snippets)
	}
}
