package swift

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type testAsset struct {
	asset domain.Asset
	body  []byte
}

type testRuntime struct {
	spi.Runtime
	spi.SmartProxyRuntime
	assets       map[domain.RepoID]map[string]testAsset
	upstream     map[string][]byte
	members      []domain.Repository
	quarantined  domain.RepoID
	deny         bool
	proxyOptions map[string]spi.ProxyCacheOptions
}

func (rt *testRuntime) Authorize(context.Context, domain.Principal, domain.Repository, domain.Permission) error {
	if rt.deny {
		return domain.Forbidden("denied by fixture")
	}
	return nil
}

func (rt *testRuntime) CheckDownload(_ context.Context, repo domain.Repository, a domain.Asset) error {
	if repo.ID == rt.quarantined && a.Path == storedPath {
		return domain.Quarantined("fixture quarantine")
	}
	return nil
}

func (rt *testRuntime) PutAsset(_ context.Context, q spi.PutAssetRequest) (domain.Asset, error) {
	data, err := io.ReadAll(q.Body)
	if err != nil {
		return domain.Asset{}, err
	}
	a := domain.Asset{Path: q.RelPath, SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), SizeBytes: int64(len(data)), ContentType: q.ContentType}
	if q.ExpectedSHA256 != "" && q.ExpectedSHA256 != a.SHA256 {
		return domain.Asset{}, domain.ChecksumMismatch("fixture checksum")
	}
	if rt.assets[q.Repository.ID] == nil {
		rt.assets[q.Repository.ID] = map[string]testAsset{}
	}
	rt.assets[q.Repository.ID][q.RelPath] = testAsset{a, data}
	return a, nil
}

func (rt *testRuntime) HeadAsset(_ context.Context, repo domain.Repository, p string) (domain.Asset, error) {
	a, ok := rt.assets[repo.ID][p]
	if !ok {
		return domain.Asset{}, domain.NotFound("fixture asset missing")
	}
	return a.asset, nil
}

func (rt *testRuntime) GetAsset(ctx context.Context, repo domain.Repository, p string) (domain.Asset, io.ReadCloser, error) {
	a, err := rt.HeadAsset(ctx, repo, p)
	if err != nil {
		return domain.Asset{}, nil, err
	}
	return a, io.NopCloser(bytes.NewReader(rt.assets[repo.ID][p].body)), nil
}

func (rt *testRuntime) ListAssets(_ context.Context, id domain.RepoID, prefix string, _ int) ([]domain.Asset, error) {
	var out []domain.Asset
	for p, a := range rt.assets[id] {
		if strings.HasPrefix(p, prefix) {
			out = append(out, a.asset)
		}
	}
	return out, nil
}

func (rt *testRuntime) ResolveGroupMembers(context.Context, domain.Repository, domain.Principal) ([]domain.Repository, error) {
	return rt.members, nil
}

func (rt *testRuntime) ResolveProxyAsset(ctx context.Context, repo domain.Repository, p string, opts spi.ProxyCacheOptions) (domain.Asset, bool, error) {
	rt.proxyOptions[p] = opts
	data, ok := rt.upstream[p]
	if !ok {
		return domain.Asset{}, false, nil
	}
	a, err := rt.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: p, Body: bytes.NewReader(data), ContentType: opts.ContentType})
	return a, err == nil, err
}

const (
	storedPath       = "packages/org/demo/1.0.0/org.demo-1.0.0.zip"
	publicPath       = "org/demo/1.0.0.zip"
	indexPathFixture = "org/demo"
)

func TestSwiftMultipartPublish(t *testing.T) {
	archive := zipFixture(t, "demo/Package.swift", "// swift-tools-version:6.0")
	for _, disposition := range []string{`form-data; name="source-archive"`, `form-data; name="source-archive"; filename="source.zip"`} {
		t.Run(disposition, func(t *testing.T) {
			repo := domain.Repository{ID: domain.NewRepoID(), Name: "local", Type: domain.RepoTypeHosted}
			rt := &testRuntime{assets: map[domain.RepoID]map[string]testAsset{}}
			var body bytes.Buffer
			form := multipart.NewWriter(&body)
			part, err := form.CreatePart(textproto.MIMEHeader{"Content-Disposition": {disposition}, "Content-Type": {"application/zip"}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := part.Write(archive); err != nil {
				t.Fatal(err)
			}
			const metadata = `{"description":"multipart metadata"}`
			if err := form.WriteField("metadata", metadata); err != nil {
				t.Fatal(err)
			}
			if err := form.Close(); err != nil {
				t.Fatal(err)
			}
			const rel = "scope/demo/1.0.0"
			req := httptest.NewRequest(http.MethodPut, "/"+rel, &body)
			req.Header.Set("Content-Type", form.FormDataContentType())
			w := httptest.NewRecorder()
			New().Serve(w, req, spi.ProtocolRequest{Repository: repo, RelPath: rel}, rt)
			if w.Code != http.StatusCreated {
				t.Fatalf("publish: %d %s", w.Code, w.Body)
			}
			c := &spi.Coordinate{Namespace: "scope", Name: "demo", Version: "1.0.0"}
			if got := rt.assets[repo.ID][archivePath(c)].body; !bytes.Equal(got, archive) {
				t.Fatal("published archive differs")
			}
			if got := rt.assets[repo.ID][releaseDir(c)+"metadata.json"].body; string(got) != metadata {
				t.Fatalf("published metadata: %s", got)
			}
		})
	}
}

func TestPackageLifecycle(t *testing.T) {
	d := New()
	hosted := domain.Repository{ID: domain.NewRepoID(), Name: "local", Type: domain.RepoTypeHosted}
	proxy := domain.Repository{ID: domain.NewRepoID(), Name: "remote", Type: domain.RepoTypeProxy}
	group := domain.Repository{ID: domain.NewRepoID(), Name: "aggregate", Type: domain.RepoTypeGroup}
	fixture := zipFixture(t, "demo/Package.swift", "// swift-tools-version:6.0")
	upstreamBytes := []byte("distinct upstream binary")
	rt := &testRuntime{assets: map[domain.RepoID]map[string]testAsset{}, members: []domain.Repository{hosted, proxy},
		upstream:     map[string][]byte{storedPath: upstreamBytes, indexPathFixture: []byte("{\"releases\":{\"1.0.0\":{\"url\":\"https://upstream.invalid/pkg\"}}}")},
		proxyOptions: map[string]spi.ProxyCacheOptions{}}
	request := func(repo domain.Repository, method, p string, b []byte, want int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		d.Serve(w, httptest.NewRequest(method, "/"+p, bytes.NewReader(b)), spi.ProtocolRequest{Repository: repo, RelPath: p, BaseURL: "https://arka.example"}, rt)
		if w.Code != want {
			t.Fatalf("%s %s/%s: got %d, want %d: %s", method, repo.Name, p, w.Code, want, w.Body)
		}
		return w
	}
	request(hosted, http.MethodPut, "org/demo/1.0.0", fixture, http.StatusCreated)
	if w := request(hosted, http.MethodGet, indexPathFixture, nil, http.StatusOK); !strings.Contains(w.Body.String(), "1.0.0") {
		t.Fatal(w.Body.String())
	}
	if w := request(proxy, http.MethodGet, indexPathFixture, nil, http.StatusOK); strings.Contains(w.Body.String(), "upstream.invalid") || !strings.Contains(w.Body.String(), "1.0.0") {
		t.Fatal(w.Body.String())
	}
	if !rt.proxyOptions[indexPathFixture].Mutable {
		t.Fatal("index did not select metadata cache TTL")
	}
	if w := request(proxy, http.MethodGet, publicPath, nil, http.StatusOK); !bytes.Equal(w.Body.Bytes(), upstreamBytes) {
		t.Fatal("proxy bytes differ")
	}
	if rt.proxyOptions[storedPath].Mutable {
		t.Fatal("archive selected metadata cache TTL")
	}
	if w := request(group, http.MethodGet, publicPath, nil, http.StatusOK); !bytes.Equal(w.Body.Bytes(), fixture) {
		t.Fatal("group precedence")
	}
	rt.quarantined = hosted.ID
	request(group, http.MethodGet, publicPath, nil, http.StatusForbidden)
	rt.deny = true
	request(hosted, http.MethodGet, indexPathFixture, nil, http.StatusForbidden)
	request(hosted, http.MethodPut, "org/demo/1.0.0", fixture, http.StatusForbidden)
}

func TestPathMigrationAndSnippets(t *testing.T) {
	d := New()
	for _, p := range []string{"../" + publicPath, publicPath + "/..", `dir\` + publicPath, "a//b", "%2e%2e/" + publicPath} {
		if _, _, err := d.ParsePath(p); err == nil {
			t.Errorf("accepted %q", p)
		}
	}
	plan, err := d.PlanMigrationAsset(spi.RemoteAsset{Path: publicPath})
	if err != nil || plan.SkipGenerated || plan.TargetPath != storedPath {
		t.Fatalf("archive plan: %+v, %v", plan, err)
	}
	plan, err = d.PlanMigrationAsset(spi.RemoteAsset{Path: indexPathFixture})
	if err != nil || !plan.SkipGenerated {
		t.Fatalf("index plan: %+v, %v", plan, err)
	}
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "migration", Type: domain.RepoTypeHosted}
	rt := &testRuntime{assets: map[domain.RepoID]map[string]testAsset{}}
	payload := zipFixture(t, "demo/Package.swift", "// swift-tools-version:6.0")
	ctx := context.Background()
	if _, err := d.ImportAsset(ctx, rt, repo, publicPath, "", bytes.NewReader(payload), strings.Repeat("0", 64)); !domain.IsCode(err, domain.ErrCodeChecksumMismatch) {
		t.Fatalf("expected checksum mismatch, got %v", err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(payload))
	a, err := d.ImportAsset(ctx, rt, repo, publicPath, "", bytes.NewReader(payload), digest)
	if err != nil || a.Path != storedPath || a.SHA256 != digest {
		t.Fatalf("import: %+v, %v", a, err)
	}
	snippets := d.ClientSnippets("https://arka.example", repo)
	if len(snippets) < 3 || !strings.Contains(snippets[0].Content, "https://arka.example/repository/migration") {
		t.Fatalf("snippets: %+v", snippets)
	}
}

func zipFixture(t *testing.T, name, content string) []byte {
	t.Helper()
	var data bytes.Buffer
	z := zip.NewWriter(&data)
	w, err := z.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(w, content); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func TestSwiftManifestAndReleaseGuard(t *testing.T) {
	d := New()
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "local", Type: domain.RepoTypeHosted}
	rt := &testRuntime{assets: map[domain.RepoID]map[string]testAsset{}}
	payload := zipFixture(t, "Package.swift", "// swift-tools-version:6.0")
	if _, err := d.ImportAsset(context.Background(), rt, repo, publicPath, "", bytes.NewReader(payload), ""); err != nil {
		t.Fatal(err)
	}
	check := func(path string, want int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		d.Serve(w, httptest.NewRequest(http.MethodGet, "/"+path, nil), spi.ProtocolRequest{Repository: repo, RelPath: path}, rt)
		if w.Code != want || w.Header().Get("Content-Version") != "1" {
			t.Fatalf("%s: %d, %s", path, w.Code, w.Body)
		}
		return w
	}
	if w := check("org/demo/1.0.0", http.StatusOK); !strings.Contains(w.Body.String(), "source-archive") {
		t.Fatal(w.Body.String())
	}
	if w := check("org/demo/1.0.0/Package.swift", http.StatusOK); w.Header().Get("Content-Type") != "text/x-swift" {
		t.Fatal(w.Header())
	}
	rt.quarantined = repo.ID
	check("org/demo/1.0.0", http.StatusForbidden)
	check("org/demo/1.0.0/Package.swift", http.StatusForbidden)
}
