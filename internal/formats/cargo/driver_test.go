package cargo

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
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
	asset := domain.Asset{
		ID:          domain.NewAssetID(),
		RepoID:      req.Repository.ID,
		Path:        req.RelPath,
		ContentType: req.ContentType,
		SizeBytes:   int64(len(data)),
		SHA256:      hex256,
		SHA1:        hex.EncodeToString(s1[:]),
		MD5:         hex.EncodeToString(sm[:]),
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

func buildPublishFrame(t *testing.T, meta publishMetadata, crateBytes []byte) []byte {
	t.Helper()
	metaJSON, err := json.Marshal(meta)
	if err != nil {
		t.Fatalf("marshal meta: %v", err)
	}
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(metaJSON)))
	buf.Write(metaJSON)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(crateBytes)))
	buf.Write(crateBytes)
	return buf.Bytes()
}

func TestSparseIndexPathAndParsePath(t *testing.T) {
	cases := map[string]string{
		"a":        "1/a",
		"ab":       "2/ab",
		"Foo":      "3/f/foo",
		"Serde":    "se/rd/serde",
		"my-crate": "my/-c/my-crate",
	}
	for name, want := range cases {
		got, err := SparseIndexPath(name)
		if err != nil || got != want {
			t.Fatalf("SparseIndexPath(%q) = (%q, %v), want %q", name, got, err, want)
		}
	}

	d := New()
	clean, coord, err := d.ParsePath("crates/serde/1.0.210/serde-1.0.210.crate")
	if err != nil || clean != "crates/serde/1.0.210/serde-1.0.210.crate" || coord == nil || coord.Name != "serde" || coord.Version != "1.0.210" {
		t.Fatalf("unexpected parse result: clean=%q coord=%+v err=%v", clean, coord, err)
	}

	// Reject path traversal & malformed sparse paths
	for _, bad := range []string{"", "../secret", "ab/cd/zzzz", "crates/foo/../bar.crate", "3/z/foo"} {
		if _, _, err := d.ParsePath(bad); err == nil {
			t.Errorf("expected ParsePath(%q) to fail", bad)
		}
	}
}

func TestConfigPublishDownloadIndexAndYank(t *testing.T) {
	d := New()
	rt := newMockRuntime()
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "cargo-hosted", Format: "cargo", Type: domain.RepoTypeHosted}

	// 1. GET config.json
	cfgReq := httptest.NewRequest(http.MethodGet, "/repository/cargo-hosted/config.json", nil)
	cfgRec := httptest.NewRecorder()
	d.Serve(cfgRec, cfgReq, spi.ProtocolRequest{Repository: repo, RelPath: "config.json", BaseURL: "https://arka.local"}, rt)
	if cfgRec.Code != http.StatusOK {
		t.Fatalf("config.json failed: %d %s", cfgRec.Code, cfgRec.Body.String())
	}
	var cfg struct {
		DL  string `json:"dl"`
		API string `json:"api"`
	}
	if err := json.Unmarshal(cfgRec.Body.Bytes(), &cfg); err != nil {
		t.Fatalf("decode config.json: %v", err)
	}
	if cfg.DL != "https://arka.local/repository/cargo-hosted/api/v1/crates" || cfg.API != "https://arka.local/repository/cargo-hosted" {
		t.Fatalf("unexpected config.json: %+v", cfg)
	}

	// 2. PUT api/v1/crates/new with binary publish frame
	cratePayload := []byte("fake-crate-tar-gz-bytes-v1")
	sum := sha256.Sum256(cratePayload)
	wantSHA := hex.EncodeToString(sum[:])

	frame := buildPublishFrame(t, publishMetadata{
		Name:     "ArkaDemo",
		Vers:     "0.1.0",
		Deps:     []publishDep{{Name: "serde", VersionReq: "^1.0", DefaultFeatures: true, Kind: "normal"}},
		Features: map[string][]string{"default": {}},
	}, cratePayload)
	pubReq := httptest.NewRequest(http.MethodPut, "/repository/cargo-hosted/api/v1/crates/new", bytes.NewReader(frame))
	pubRec := httptest.NewRecorder()
	d.Serve(pubRec, pubReq, spi.ProtocolRequest{Repository: repo, RelPath: "api/v1/crates/new", BaseURL: "https://arka.local"}, rt)
	if pubRec.Code != http.StatusOK {
		t.Fatalf("publish failed: %d %s", pubRec.Code, pubRec.Body.String())
	}
	if !strings.Contains(pubRec.Body.String(), `"warnings"`) {
		t.Fatalf("expected warnings payload, got %s", pubRec.Body.String())
	}

	// Verify stored crate asset and coordinate
	storedPath := "crates/ArkaDemo/0.1.0/ArkaDemo-0.1.0.crate"
	obj, ok := rt.assets[repo.ID][storedPath]
	if !ok {
		t.Fatalf("expected crate stored at %s", storedPath)
	}
	if obj.coord == nil || obj.coord.Name != "ArkaDemo" || obj.coord.Version != "0.1.0" {
		t.Fatalf("unexpected coordinate: %+v", obj.coord)
	}

	// 3. GET sparse index ar/ka/arkademo
	idxReq := httptest.NewRequest(http.MethodGet, "/repository/cargo-hosted/ar/ka/arkademo", nil)
	idxRec := httptest.NewRecorder()
	d.Serve(idxRec, idxReq, spi.ProtocolRequest{Repository: repo, RelPath: "ar/ka/arkademo"}, rt)
	if idxRec.Code != http.StatusOK {
		t.Fatalf("sparse index failed: %d %s", idxRec.Code, idxRec.Body.String())
	}
	entries, err := parseIndexEntries(idxRec.Body.Bytes(), "arkademo")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Cksum != wantSHA || entries[0].Yanked {
		t.Fatalf("unexpected index entries: %+v (want cksum=%s)", entries, wantSHA)
	}

	// 4. GET api/v1/crates/ArkaDemo/0.1.0/download
	dlReq := httptest.NewRequest(http.MethodGet, "/repository/cargo-hosted/api/v1/crates/ArkaDemo/0.1.0/download", nil)
	dlRec := httptest.NewRecorder()
	d.Serve(dlRec, dlReq, spi.ProtocolRequest{Repository: repo, RelPath: "api/v1/crates/ArkaDemo/0.1.0/download"}, rt)
	if dlRec.Code != http.StatusOK || !bytes.Equal(dlRec.Body.Bytes(), cratePayload) {
		t.Fatalf("crate download failed: %d %q", dlRec.Code, dlRec.Body.String())
	}

	// 5. DELETE yank -> yanked=true, then PUT unyank -> yanked=false
	yankReq := httptest.NewRequest(http.MethodDelete, "/repository/cargo-hosted/api/v1/crates/ArkaDemo/0.1.0/yank", nil)
	yankRec := httptest.NewRecorder()
	d.Serve(yankRec, yankReq, spi.ProtocolRequest{Repository: repo, RelPath: "api/v1/crates/ArkaDemo/0.1.0/yank"}, rt)
	if yankRec.Code != http.StatusOK || !strings.Contains(yankRec.Body.String(), `"ok":true`) {
		t.Fatalf("yank failed: %d %s", yankRec.Code, yankRec.Body.String())
	}
	idxRec2 := httptest.NewRecorder()
	d.Serve(idxRec2, httptest.NewRequest(http.MethodGet, "/repository/cargo-hosted/ar/ka/arkademo", nil), spi.ProtocolRequest{Repository: repo, RelPath: "ar/ka/arkademo"}, rt)
	if e, err := parseIndexEntries(idxRec2.Body.Bytes(), "arkademo"); err != nil || len(e) != 1 || !e[0].Yanked {
		t.Fatalf("expected yanked=true, got %+v", e)
	}

	unyankReq := httptest.NewRequest(http.MethodPut, "/repository/cargo-hosted/api/v1/crates/ArkaDemo/0.1.0/unyank", nil)
	unyankRec := httptest.NewRecorder()
	d.Serve(unyankRec, unyankReq, spi.ProtocolRequest{Repository: repo, RelPath: "api/v1/crates/ArkaDemo/0.1.0/unyank"}, rt)
	if unyankRec.Code != http.StatusOK || !strings.Contains(unyankRec.Body.String(), `"ok":true`) {
		t.Fatalf("unyank failed: %d %s", unyankRec.Code, unyankRec.Body.String())
	}
	idxRec3 := httptest.NewRecorder()
	d.Serve(idxRec3, httptest.NewRequest(http.MethodGet, "/repository/cargo-hosted/ar/ka/arkademo", nil), spi.ProtocolRequest{Repository: repo, RelPath: "ar/ka/arkademo"}, rt)
	if e, err := parseIndexEntries(idxRec3.Body.Bytes(), "arkademo"); err != nil || len(e) != 1 || e[0].Yanked {
		t.Fatalf("expected yanked=false after unyank, got %+v", e)
	}
}

func TestProxyAndGroupSparseIndexAndDownload(t *testing.T) {
	d := New()
	rt := newMockRuntime()

	hosted := domain.Repository{ID: domain.NewRepoID(), Name: "cargo-hosted", Format: "cargo", Type: domain.RepoTypeHosted}
	proxy := domain.Repository{ID: domain.NewRepoID(), Name: "cargo-proxy", Format: "cargo", Type: domain.RepoTypeProxy}
	group := domain.Repository{ID: domain.NewRepoID(), Name: "cargo-group", Format: "cargo", Type: domain.RepoTypeGroup}
	rt.groupMap[group.ID] = []domain.Repository{hosted, proxy}

	// Publish 2.0.0 to hosted
	frame := buildPublishFrame(t, publishMetadata{Name: "foo", Vers: "2.0.0"}, []byte("hosted-foo-2.0.0"))
	rec := httptest.NewRecorder()
	d.Serve(rec, httptest.NewRequest(http.MethodPut, "/repository/cargo-hosted/api/v1/crates/new", bytes.NewReader(frame)), spi.ProtocolRequest{Repository: hosted, RelPath: "api/v1/crates/new"}, rt)
	if rec.Code != http.StatusOK {
		t.Fatalf("hosted publish failed: %d %s", rec.Code, rec.Body.String())
	}

	// Proxy upstream has 1.0.0
	rt.upstream["3/f/foo"] = func() (*spi.UpstreamResponse, error) {
		line := `{"name":"foo","vers":"1.0.0","deps":[],"cksum":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","features":{},"yanked":false}` + "\n"
		return &spi.UpstreamResponse{StatusCode: http.StatusOK, ContentType: "text/plain", Body: io.NopCloser(strings.NewReader(line))}, nil
	}
	rt.upstream["api/v1/crates/foo/1.0.0/download"] = func() (*spi.UpstreamResponse, error) {
		return &spi.UpstreamResponse{StatusCode: http.StatusOK, ContentType: "application/gzip", Body: io.NopCloser(strings.NewReader("upstream-foo-1.0.0"))}, nil
	}

	// Group merges 2.0.0 (hosted) and 1.0.0 (proxy)
	idxRec := httptest.NewRecorder()
	d.Serve(idxRec, httptest.NewRequest(http.MethodGet, "/repository/cargo-group/3/f/foo", nil), spi.ProtocolRequest{Repository: group, RelPath: "3/f/foo"}, rt)
	if idxRec.Code != http.StatusOK {
		t.Fatalf("group sparse index failed: %d %s", idxRec.Code, idxRec.Body.String())
	}
	entries, err := parseIndexEntries(idxRec.Body.Bytes(), "foo")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 merged versions, got %d: %s", len(entries), idxRec.Body.String())
	}

	// Group download resolves 1.0.0 from proxy and caches it
	dlRec := httptest.NewRecorder()
	d.Serve(dlRec, httptest.NewRequest(http.MethodGet, "/repository/cargo-group/api/v1/crates/foo/1.0.0/download", nil), spi.ProtocolRequest{Repository: group, RelPath: "api/v1/crates/foo/1.0.0/download"}, rt)
	if dlRec.Code != http.StatusOK || dlRec.Body.String() != "upstream-foo-1.0.0" {
		t.Fatalf("group download failed: %d %q", dlRec.Code, dlRec.Body.String())
	}
	if _, ok := rt.assets[proxy.ID]["crates/foo/1.0.0/foo-1.0.0.crate"]; !ok {
		t.Fatal("expected proxy cache to contain downloaded crate")
	}
}

func TestDescriptorAndSnippets(t *testing.T) {
	d := New()
	desc := d.Descriptor()
	if desc.Name != "cargo" || desc.DisplayName != "Cargo (Rust)" || !desc.Capabilities.Hosted || !desc.Capabilities.Proxy || !desc.Capabilities.Group || !desc.Capabilities.NexusPathCompat {
		t.Fatalf("unexpected descriptor: %+v", desc)
	}
	snippets := d.ClientSnippets("https://arka.example.com", domain.Repository{Name: "cargo-hosted", Type: domain.RepoTypeHosted})
	if len(snippets) < 2 || !strings.Contains(snippets[0].Content, "sparse+https://arka.example.com/repository/cargo-hosted/") || !strings.Contains(snippets[1].Content, "cargo publish") {
		t.Fatalf("unexpected snippets: %+v", snippets)
	}
}
