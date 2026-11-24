package pypi

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"mime/multipart"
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
	hex1 := hex.EncodeToString(s1[:])
	hexM := hex.EncodeToString(sm[:])

	if req.ExpectedSHA256 != "" && !strings.EqualFold(req.ExpectedSHA256, hex256) {
		return domain.Asset{}, domain.ChecksumMismatch("sha256 mismatch")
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

func TestPEP503NormalizationAndParsePath(t *testing.T) {
	cases := map[string]string{
		"My_Awesome.Pkg--1": "my-awesome-pkg-1",
		"Flask_SQLAlchemy":  "flask-sqlalchemy",
		"zope.interface":    "zope-interface",
		"requests":          "requests",
	}
	for in, want := range cases {
		if got := NormalizeName(in); got != want {
			t.Fatalf("NormalizeName(%q) = %q, want %q", in, got, want)
		}
	}

	d := New()
	clean, coord, err := d.ParsePath("packages/My_Pkg.Demo/1.2.3/my_pkg_demo-1.2.3-py3-none-any.whl")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if clean != "packages/my-pkg-demo/1.2.3/my_pkg_demo-1.2.3-py3-none-any.whl" {
		t.Fatalf("unexpected clean path: %q", clean)
	}
	if coord == nil || coord.Name != "my-pkg-demo" || coord.Version != "1.2.3" {
		t.Fatalf("unexpected coord: %+v", coord)
	}

	// Path traversal rejected
	if _, _, err := d.ParsePath("packages/../secret/1.0/x.whl"); err == nil {
		t.Fatal("expected traversal path rejected")
	}
}

func makeTwineUploadRequest(t *testing.T, name, version, filename, sha256Hex string, content []byte) *http.Request {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("name", name)
	_ = mw.WriteField("version", version)
	if sha256Hex != "" {
		_ = mw.WriteField("sha256_digest", sha256Hex)
	}
	_ = mw.WriteField("filetype", "bdist_wheel")
	fw, err := mw.CreateFormFile("content", filename)
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	_, _ = fw.Write(content)
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/repository/pypi-hosted/", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req
}

func TestTwineUploadSimpleIndexAndDownload(t *testing.T) {
	d := New()
	rt := newMockRuntime()
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "pypi-hosted", Format: "pypi", Type: domain.RepoTypeHosted}

	whlBytes := []byte("PK-fake-wheel-contents")
	s := sha256.Sum256(whlBytes)
	whlSHA := hex.EncodeToString(s[:])

	// Upload with valid SHA-256 and unnormalized package name.
	upReq := makeTwineUploadRequest(t, "My_Cool.Lib", "0.4.2", "my_cool_lib-0.4.2-py3-none-any.whl", whlSHA, whlBytes)
	upRec := httptest.NewRecorder()
	d.Serve(upRec, upReq, spi.ProtocolRequest{Repository: repo, RelPath: "", BaseURL: "https://arka.local"}, rt)
	if upRec.Code != http.StatusOK {
		t.Fatalf("twine upload failed: %d %s", upRec.Code, upRec.Body.String())
	}

	storedPath := "packages/my-cool-lib/0.4.2/my_cool_lib-0.4.2-py3-none-any.whl"
	obj, ok := rt.assets[repo.ID][storedPath]
	if !ok {
		t.Fatalf("expected stored asset at %s", storedPath)
	}
	if obj.coord == nil || obj.coord.Name != "my-cool-lib" || obj.coord.Version != "0.4.2" {
		t.Fatalf("unexpected coordinate: %+v", obj.coord)
	}

	// Upload with wrong SHA-256 must fail with 400.
	badReq := makeTwineUploadRequest(t, "My_Cool.Lib", "0.4.3", "my_cool_lib-0.4.3-py3-none-any.whl", strings.Repeat("0", 64), whlBytes)
	badRec := httptest.NewRecorder()
	d.Serve(badRec, badReq, spi.ProtocolRequest{Repository: repo, RelPath: "", BaseURL: "https://arka.local"}, rt)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on sha256 mismatch, got %d: %s", badRec.Code, badRec.Body.String())
	}

	// GET /simple/ lists normalized project name.
	rootReq := httptest.NewRequest(http.MethodGet, "/repository/pypi-hosted/simple/", nil)
	rootRec := httptest.NewRecorder()
	d.Serve(rootRec, rootReq, spi.ProtocolRequest{Repository: repo, RelPath: "simple/", BaseURL: "https://arka.local"}, rt)
	if rootRec.Code != http.StatusOK || !strings.Contains(rootRec.Body.String(), `<a href="my-cool-lib/">my-cool-lib</a>`) {
		t.Fatalf("unexpected root simple index: status=%d body=%s", rootRec.Code, rootRec.Body.String())
	}

	// GET /simple/My_Cool.Lib/ resolves normalized project and includes #sha256 anchor.
	projReq := httptest.NewRequest(http.MethodGet, "/repository/pypi-hosted/simple/My_Cool.Lib/", nil)
	projRec := httptest.NewRecorder()
	d.Serve(projRec, projReq, spi.ProtocolRequest{Repository: repo, RelPath: "simple/My_Cool.Lib/", BaseURL: "https://arka.local"}, rt)
	if projRec.Code != http.StatusOK {
		t.Fatalf("project simple index failed: %d %s", projRec.Code, projRec.Body.String())
	}
	wantAnchor := `#sha256=` + whlSHA
	if !strings.Contains(projRec.Body.String(), wantAnchor) || !strings.Contains(projRec.Body.String(), "my_cool_lib-0.4.2-py3-none-any.whl") {
		t.Fatalf("expected sha256 anchor %s in body: %s", wantAnchor, projRec.Body.String())
	}

	// GET /packages/... downloads wheel.
	dlReq := httptest.NewRequest(http.MethodGet, "/repository/pypi-hosted/"+storedPath, nil)
	dlRec := httptest.NewRecorder()
	d.Serve(dlRec, dlReq, spi.ProtocolRequest{Repository: repo, RelPath: storedPath, BaseURL: "https://arka.local"}, rt)
	if dlRec.Code != http.StatusOK || !bytes.Equal(dlRec.Body.Bytes(), whlBytes) {
		t.Fatalf("wheel download failed: status=%d body=%q", dlRec.Code, dlRec.Body.String())
	}
}

func TestGroupAndProxySimpleAggregation(t *testing.T) {
	d := New()
	rt := newMockRuntime()

	hosted := domain.Repository{ID: domain.NewRepoID(), Name: "pypi-hosted", Format: "pypi", Type: domain.RepoTypeHosted}
	proxy := domain.Repository{ID: domain.NewRepoID(), Name: "pypi-proxy", Format: "pypi", Type: domain.RepoTypeProxy}
	group := domain.Repository{ID: domain.NewRepoID(), Name: "pypi-group", Format: "pypi", Type: domain.RepoTypeGroup}
	rt.groupMap[group.ID] = []domain.Repository{hosted, proxy}

	// Hosted has 2.0.0
	_, err := d.ImportAsset(context.Background(), rt, hosted, "packages/demo/2.0.0/demo-2.0.0-py3-none-any.whl", "", strings.NewReader("hosted-whl"), "")
	if err != nil {
		t.Fatalf("import hosted: %v", err)
	}

	// Proxy upstream has 1.0.0
	upWhl := []byte("upstream-whl")
	upSum := sha256.Sum256(upWhl)
	upSHA := hex.EncodeToString(upSum[:])
	rt.upstream["simple/demo/"] = func() (*spi.UpstreamResponse, error) {
		htmlBody := `<html><body><a href="../../packages/demo/1.0.0/demo-1.0.0-py3-none-any.whl#sha256=` + upSHA + `">demo-1.0.0-py3-none-any.whl</a></body></html>`
		return &spi.UpstreamResponse{
			StatusCode:  http.StatusOK,
			ContentType: "text/html",
			Body:        io.NopCloser(strings.NewReader(htmlBody)),
		}, nil
	}
	rt.upstream["packages/demo/1.0.0/demo-1.0.0-py3-none-any.whl"] = func() (*spi.UpstreamResponse, error) {
		return &spi.UpstreamResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/zip",
			Body:        io.NopCloser(bytes.NewReader(upWhl)),
		}, nil
	}

	// Group simple index merges both hosted 2.0.0 and proxy 1.0.0
	grpReq := httptest.NewRequest(http.MethodGet, "/repository/pypi-group/simple/demo/", nil)
	grpRec := httptest.NewRecorder()
	d.Serve(grpRec, grpReq, spi.ProtocolRequest{Repository: group, RelPath: "simple/demo/", BaseURL: "https://arka.local"}, rt)
	if grpRec.Code != http.StatusOK {
		t.Fatalf("group simple index failed: %d %s", grpRec.Code, grpRec.Body.String())
	}
	body := grpRec.Body.String()
	if !strings.Contains(body, "demo-2.0.0-py3-none-any.whl") || !strings.Contains(body, "demo-1.0.0-py3-none-any.whl") || !strings.Contains(body, "#sha256="+upSHA) {
		t.Fatalf("expected merged simple index links, got:\n%s", body)
	}

	// Group package download fetches from proxy member and caches it.
	dlReq := httptest.NewRequest(http.MethodGet, "/repository/pypi-group/packages/demo/1.0.0/demo-1.0.0-py3-none-any.whl", nil)
	dlRec := httptest.NewRecorder()
	d.Serve(dlRec, dlReq, spi.ProtocolRequest{Repository: group, RelPath: "packages/demo/1.0.0/demo-1.0.0-py3-none-any.whl", BaseURL: "https://arka.local"}, rt)
	if dlRec.Code != http.StatusOK || !bytes.Equal(dlRec.Body.Bytes(), upWhl) {
		t.Fatalf("group wheel proxy download failed: status=%d body=%q", dlRec.Code, dlRec.Body.String())
	}
}

func TestDescriptorAndSnippets(t *testing.T) {
	d := New()
	desc := d.Descriptor()
	if desc.Name != "pypi" || desc.DisplayName != "PyPI" || !desc.Capabilities.Hosted || !desc.Capabilities.Proxy || !desc.Capabilities.Group || !desc.Capabilities.NexusPathCompat {
		t.Fatalf("unexpected descriptor: %+v", desc)
	}
	snippets := d.ClientSnippets("https://arka.example.com", domain.Repository{Name: "pypi-hosted", Type: domain.RepoTypeHosted})
	if len(snippets) < 2 {
		t.Fatalf("expected at least 2 snippets, got %d", len(snippets))
	}
	if !strings.Contains(snippets[0].Content, "index-url = https://arka.example.com/repository/pypi-hosted/simple/") {
		t.Fatalf("unexpected pip.conf snippet: %s", snippets[0].Content)
	}
	if !strings.Contains(snippets[1].Content, "twine upload") || !strings.Contains(snippets[1].Content, "[distutils]") {
		t.Fatalf("unexpected .pypirc snippet: %s", snippets[1].Content)
	}
}
