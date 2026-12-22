package helm

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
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
	mu           sync.RWMutex
	assets       map[domain.RepoID]map[string]storedObject
	groupMap     map[domain.RepoID][]domain.Repository
	upstream     map[string]func() (*spi.UpstreamResponse, error)
	repoUpstream map[domain.RepoID]map[string]func() (*spi.UpstreamResponse, error)
}

func newMockRuntime() *mockRuntime {
	return &mockRuntime{
		assets:       make(map[domain.RepoID]map[string]storedObject),
		groupMap:     make(map[domain.RepoID][]domain.Repository),
		upstream:     make(map[string]func() (*spi.UpstreamResponse, error)),
		repoUpstream: make(map[domain.RepoID]map[string]func() (*spi.UpstreamResponse, error)),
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
	asset := domain.Asset{UpstreamETag: req.UpstreamETag,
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
	if req.Coordinate != nil {
		id := domain.NewArtifactID()
		asset.ArtifactID = &id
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

func (m *mockRuntime) GetAssetArtifact(_ context.Context, repo domain.Repository, asset domain.Asset) (domain.Artifact, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	obj := m.assets[repo.ID][asset.Path]
	if obj.coord == nil || asset.ArtifactID == nil || obj.asset.ArtifactID == nil || *asset.ArtifactID != *obj.asset.ArtifactID {
		return domain.Artifact{}, domain.NotFound("artifact not found")
	}
	return domain.Artifact{ID: *asset.ArtifactID, RepoID: repo.ID,
		Name: obj.coord.Name, Version: obj.coord.Version, Attributes: obj.coord.Attributes}, nil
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

func (m *mockRuntime) FetchUpstream(_ context.Context, repo domain.Repository, relPath string) (*spi.UpstreamResponse, error) {
	m.mu.RLock()
	fn, ok := m.repoUpstream[repo.ID][relPath]
	if !ok {
		fn, ok = m.upstream[relPath]
	}
	m.mu.RUnlock()
	if !ok {
		return &spi.UpstreamResponse{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(""))}, nil
	}
	return fn()
}

func (m *mockRuntime) FetchUpstreamWithOptions(ctx context.Context, repo domain.Repository, base string, opts spi.UpstreamFetchOptions) (*spi.UpstreamResponse, error) {
	if opts.Reference == "" {
		return m.FetchUpstream(ctx, repo, base)
	}
	if base != "index.yaml" || !strings.HasPrefix(opts.ResourcePath, "charts/") {
		return nil, domain.InvalidInput("Helm reference fetch must bind to the chart resource")
	}
	origin := "https://charts.example.com"
	if repo.Upstream != nil {
		origin = repo.Upstream.URL
	}
	target, err := url.Parse(spi.ResolveUpstreamReference(strings.TrimRight(origin, "/")+"/"+base, opts.Reference))
	if err != nil {
		return nil, err
	}
	return m.FetchUpstream(ctx, repo, strings.TrimPrefix(target.RequestURI(), "/"))
}

func (m *mockRuntime) Authorize(_ context.Context, _ domain.Principal, _ domain.Repository, _ domain.Permission) error {
	return nil
}

func (m *mockRuntime) PublishEvent(_ context.Context, _ spi.Event) {}

func buildChartTgz(t testing.TB, chartDir, chartYAML string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)
	data := []byte(chartYAML)
	hdr := &tar.Header{
		Name: chartDir + "/Chart.yaml",
		Mode: 0644,
		Size: int64(len(data)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatalf("write tar header: %v", err)
	}
	if _, err := tw.Write(data); err != nil {
		t.Fatalf("write tar body: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	return buf.Bytes()
}

func TestParsePathValidation(t *testing.T) {
	d := New()

	clean, coord, err := d.ParsePath("charts/my-app-1.2.3.tgz")
	if err != nil || clean != "charts/my-app-1.2.3.tgz" || coord == nil || coord.Name != "my-app" || coord.Version != "1.2.3" {
		t.Fatalf("unexpected parse: clean=%q coord=%+v err=%v", clean, coord, err)
	}

	if clean, coord, err := d.ParsePath("index.yaml"); err != nil || clean != "index.yaml" || coord != nil {
		t.Fatalf("unexpected index parse: clean=%q coord=%+v err=%v", clean, coord, err)
	}

	for _, bad := range []string{"", "../secret.tgz", "charts/../evil.tgz", "charts/not-a-tgz.zip", "unknown/path"} {
		if _, _, err := d.ParsePath(bad); err == nil {
			t.Errorf("expected ParsePath(%q) to fail", bad)
		}
	}
}

func TestPutPostUploadIndexGenerationAndDownload(t *testing.T) {
	d := New()
	rt := newMockRuntime()
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "helm-hosted", Format: "helm", Type: domain.RepoTypeHosted}

	// 1. PUT /charts/webapp-0.1.0.tgz
	tgz1 := buildChartTgz(t, "webapp", `apiVersion: v2
name: webapp
version: 0.1.0
appVersion: "1.0.0"
description: Web application chart
`)
	sum1 := sha256.Sum256(tgz1)
	sha1Hex := hex.EncodeToString(sum1[:])

	putReq := httptest.NewRequest(http.MethodPut, "/repository/helm-hosted/charts/webapp-0.1.0.tgz", bytes.NewReader(tgz1))
	putRec := httptest.NewRecorder()
	d.Serve(putRec, putReq, spi.ProtocolRequest{Repository: repo, RelPath: "charts/webapp-0.1.0.tgz"}, rt)
	if putRec.Code != http.StatusCreated {
		t.Fatalf("PUT chart failed: %d %s", putRec.Code, putRec.Body.String())
	}

	// Verify coordinate + Chart metadata attributes
	obj := rt.assets[repo.ID]["charts/webapp-0.1.0.tgz"]
	if obj.coord == nil || obj.coord.Name != "webapp" || obj.coord.Version != "0.1.0" {
		t.Fatalf("unexpected coord: %+v", obj.coord)
	}
	var attrs ChartMeta
	if err := json.Unmarshal(obj.coord.Attributes, &attrs); err != nil || attrs.AppVersion != "1.0.0" || attrs.Description != "Web application chart" {
		t.Fatalf("unexpected attributes: %s (err=%v)", string(obj.coord.Attributes), err)
	}

	// 2. ChartMuseum POST /api/charts with multipart "chart" field
	tgz2 := buildChartTgz(t, "webapp", `apiVersion: v2
name: webapp
version: 0.2.0
appVersion: "2.0.0"
description: Web application v2
`)
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	fw, _ := mw.CreateFormFile("chart", "webapp-0.2.0.tgz")
	_, _ = fw.Write(tgz2)
	_ = mw.Close()

	postReq := httptest.NewRequest(http.MethodPost, "/repository/helm-hosted/api/charts", &mpBuf)
	postReq.Header.Set("Content-Type", mw.FormDataContentType())
	postRec := httptest.NewRecorder()
	d.Serve(postRec, postReq, spi.ProtocolRequest{Repository: repo, RelPath: "api/charts"}, rt)
	if postRec.Code != http.StatusCreated || !strings.Contains(postRec.Body.String(), `"saved":true`) {
		t.Fatalf("POST /api/charts multipart failed: %d %s", postRec.Code, postRec.Body.String())
	}

	// 3. ChartMuseum POST /api/charts with raw .tgz body
	tgz3 := buildChartTgz(t, "redis", `apiVersion: v2
name: redis
version: 1.0.0
appVersion: "7.2"
description: Redis cache chart
`)
	rawPostReq := httptest.NewRequest(http.MethodPost, "/repository/helm-hosted/api/charts", bytes.NewReader(tgz3))
	rawPostRec := httptest.NewRecorder()
	d.Serve(rawPostRec, rawPostReq, spi.ProtocolRequest{Repository: repo, RelPath: "api/charts"}, rt)
	if rawPostRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/charts raw failed: %d %s", rawPostRec.Code, rawPostRec.Body.String())
	}

	// 4. GET /index.yaml contains all charts with digest, urls, appVersion, description
	idxReq := httptest.NewRequest(http.MethodGet, "/repository/helm-hosted/index.yaml", nil)
	idxRec := httptest.NewRecorder()
	d.Serve(idxRec, idxReq, spi.ProtocolRequest{Repository: repo, RelPath: "index.yaml"}, rt)
	if idxRec.Code != http.StatusOK {
		t.Fatalf("GET index.yaml failed: %d %s", idxRec.Code, idxRec.Body.String())
	}
	yamlBody := idxRec.Body.String()
	for _, want := range []string{
		"apiVersion: v1",
		"webapp:",
		"redis:",
		"charts/webapp-0.1.0.tgz",
		"charts/webapp-0.2.0.tgz",
		"charts/redis-1.0.0.tgz",
		sha1Hex,
		`"Web application chart"`,
		`"1.0.0"`,
	} {
		if !strings.Contains(yamlBody, want) {
			t.Fatalf("index.yaml missing %q:\n%s", want, yamlBody)
		}
	}

	// 5. GET /charts/webapp-0.1.0.tgz downloads original bytes
	dlRec := httptest.NewRecorder()
	d.Serve(dlRec, httptest.NewRequest(http.MethodGet, "/repository/helm-hosted/charts/webapp-0.1.0.tgz", nil), spi.ProtocolRequest{Repository: repo, RelPath: "charts/webapp-0.1.0.tgz"}, rt)
	if dlRec.Code != http.StatusOK || !bytes.Equal(dlRec.Body.Bytes(), tgz1) {
		t.Fatalf("download failed: %d len=%d", dlRec.Code, dlRec.Body.Len())
	}
}

func TestProxyAndGroupIndexMergeAndDownload(t *testing.T) {
	d := New()
	rt := newMockRuntime()

	hosted := domain.Repository{ID: domain.NewRepoID(), Name: "helm-hosted", Format: "helm", Type: domain.RepoTypeHosted}
	proxy := domain.Repository{ID: domain.NewRepoID(), Name: "helm-proxy", Format: "helm", Type: domain.RepoTypeProxy}
	group := domain.Repository{ID: domain.NewRepoID(), Name: "helm-group", Format: "helm", Type: domain.RepoTypeGroup}
	rt.groupMap[group.ID] = []domain.Repository{hosted, proxy}

	// Hosted has internal-app 1.0.0
	hostedTgz := buildChartTgz(t, "internal-app", "apiVersion: v2\nname: internal-app\nversion: 1.0.0\ndescription: Internal\n")
	if _, err := d.ImportAsset(context.Background(), rt, hosted, "charts/internal-app-1.0.0.tgz", "", bytes.NewReader(hostedTgz), ""); err != nil {
		t.Fatalf("import hosted chart: %v", err)
	}

	// Proxy upstream has nginx 15.0.0
	upstreamTgz := buildChartTgz(t, "nginx", "apiVersion: v2\nname: nginx\nversion: 15.0.0\nappVersion: 1.25.0\ndescription: Upstream nginx\n")
	upSum := sha256.Sum256(upstreamTgz)
	upSHA := hex.EncodeToString(upSum[:])
	upstreamIndex := `apiVersion: v1
entries:
  nginx:
  - apiVersion: v2
    appVersion: "1.25.0"
    created: "2026-01-01T00:00:00Z"
    description: Upstream nginx
    digest: ` + upSHA + `
    name: nginx
    urls:
    - https://charts.example.com/nginx-15.0.0.tgz
    version: 15.0.0
`
	rt.upstream["index.yaml"] = func() (*spi.UpstreamResponse, error) {
		return &spi.UpstreamResponse{StatusCode: http.StatusOK, ContentType: "application/x-yaml", Body: io.NopCloser(strings.NewReader(upstreamIndex))}, nil
	}
	rt.upstream["nginx-15.0.0.tgz"] = func() (*spi.UpstreamResponse, error) {
		return &spi.UpstreamResponse{StatusCode: http.StatusOK, ContentType: "application/gzip", Body: io.NopCloser(bytes.NewReader(upstreamTgz))}, nil
	}

	// Group merges hosted + proxy index.yaml
	idxRec := httptest.NewRecorder()
	d.Serve(idxRec, httptest.NewRequest(http.MethodGet, "/repository/helm-group/index.yaml", nil), spi.ProtocolRequest{Repository: group, RelPath: "index.yaml"}, rt)
	if idxRec.Code != http.StatusOK {
		t.Fatalf("group index failed: %d %s", idxRec.Code, idxRec.Body.String())
	}
	body := idxRec.Body.String()
	if !strings.Contains(body, "internal-app:") || !strings.Contains(body, "nginx:") || !strings.Contains(body, "charts/nginx-15.0.0.tgz") {
		t.Fatalf("expected merged group index.yaml, got:\n%s", body)
	}

	// Group downloads nginx-15.0.0.tgz from the indexed upstream URL and caches it
	dlRec := httptest.NewRecorder()
	d.Serve(dlRec, httptest.NewRequest(http.MethodGet, "/repository/helm-group/charts/nginx-15.0.0.tgz", nil), spi.ProtocolRequest{Repository: group, RelPath: "charts/nginx-15.0.0.tgz"}, rt)
	if dlRec.Code != http.StatusOK || !bytes.Equal(dlRec.Body.Bytes(), upstreamTgz) {
		t.Fatalf("group chart download failed: %d", dlRec.Code)
	}
	if _, ok := rt.assets[proxy.ID]["charts/nginx-15.0.0.tgz"]; !ok {
		t.Fatal("expected proxy cache to store charts/nginx-15.0.0.tgz")
	}
}

func TestDescriptorAndSnippets(t *testing.T) {
	d := New()
	desc := d.Descriptor()
	if desc.Name != "helm" || desc.DisplayName != "Helm Charts" || !desc.Capabilities.Hosted || !desc.Capabilities.Proxy || !desc.Capabilities.Group || !desc.Capabilities.NexusPathCompat {
		t.Fatalf("unexpected descriptor: %+v", desc)
	}
	snippets := d.ClientSnippets("https://arka.example.com", domain.Repository{Name: "helm-hosted", Type: domain.RepoTypeHosted})
	if len(snippets) < 2 || !strings.Contains(snippets[0].Content, "helm repo add") || !strings.Contains(snippets[0].Content, "helm pull") || !strings.Contains(snippets[1].Content, "--upload-file") {
		t.Fatalf("unexpected snippets: %+v", snippets)
	}
}

func TestIndexNumericPrereleasePrecedence(t *testing.T) {
	raw := renderIndexYAML(map[string][]indexEntry{"app": {
		{Name: "app", Version: "1.0.0-rc.2"}, {Name: "app", Version: "1.0.0-rc.10"}, {Name: "app", Version: "1.0.0-rc.100"}, {Name: "app", Version: "1.0.0"},
	}})
	last := -1
	for _, v := range []string{"1.0.0", "1.0.0-rc.100", "1.0.0-rc.10", "1.0.0-rc.2"} {
		pos := strings.Index(string(raw), "version: "+yamlQuote(v)+"\n")
		if pos <= last {
			t.Fatalf("unexpected order at %s: %s", v, raw)
		}
		last = pos
	}
}
