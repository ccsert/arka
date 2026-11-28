package ohpm

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type testStorage struct {
	spi.Runtime
	data map[string][]byte
}

func (s *testStorage) PutAsset(_ context.Context, request spi.PutAssetRequest) (domain.Asset, error) {
	body, err := io.ReadAll(request.Body)
	if err != nil {
		return domain.Asset{}, err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(body))
	if request.ExpectedSHA256 != "" && request.ExpectedSHA256 != digest {
		return domain.Asset{}, domain.ChecksumMismatch("bad checksum")
	}
	s.data[request.RelPath] = body
	return s.HeadAsset(context.Background(), request.Repository, request.RelPath)
}
func (s *testStorage) HeadAsset(_ context.Context, _ domain.Repository, path string) (domain.Asset, error) {
	data, ok := s.data[path]
	if !ok {
		return domain.Asset{}, domain.NotFound("missing package")
	}
	return domain.Asset{Path: path, SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), SizeBytes: int64(len(data))}, nil
}
func (s *testStorage) GetAsset(ctx context.Context, repo domain.Repository, path string) (domain.Asset, io.ReadCloser, error) {
	asset, err := s.HeadAsset(ctx, repo, path)
	return asset, io.NopCloser(bytes.NewReader(s.data[path])), err
}
func (s *testStorage) ListAssets(_ context.Context, _ domain.RepoID, prefix string, _ int) ([]domain.Asset, error) {
	var result []domain.Asset
	for name := range s.data {
		if strings.HasPrefix(name, prefix) {
			asset, _ := s.HeadAsset(context.Background(), domain.Repository{}, name)
			result = append(result, asset)
		}
	}
	return result, nil
}

type testRuntime struct {
	*testStorage
	upstream            map[string][]byte
	members             []domain.Repository
	denied, quarantined bool
}

func (s *testRuntime) Authorize(context.Context, domain.Principal, domain.Repository, domain.Permission) error {
	if s.denied {
		return domain.Forbidden("denied")
	}
	return nil
}
func (s *testRuntime) ResolveGroupMembers(context.Context, domain.Repository, domain.Principal) ([]domain.Repository, error) {
	return s.members, nil
}
func (s *testRuntime) CheckDownload(context.Context, domain.Repository, domain.Asset) error {
	if s.quarantined {
		return domain.Quarantined("blocked")
	}
	return nil
}
func (s *testRuntime) FetchUpstream(_ context.Context, _ domain.Repository, rel string) (*spi.UpstreamResponse, error) {
	data, ok := s.upstream[rel]
	status := http.StatusNotFound
	if ok {
		status = http.StatusOK
	}
	return &spi.UpstreamResponse{StatusCode: status, Body: io.NopCloser(bytes.NewReader(data))}, nil
}
func (s *testRuntime) FetchUpstreamWithOptions(ctx context.Context, repo domain.Repository, rel string, opts spi.UpstreamFetchOptions) (*spi.UpstreamResponse, error) {
	if opts.Reference != "" {
		rel = strings.TrimPrefix(opts.Reference, "https://upstream.test/")
	}
	return s.FetchUpstream(ctx, repo, rel)
}

func TestDriverRepositoryModes(t *testing.T) {
	d := New()
	ctx := context.Background()
	hosted := domain.Repository{Name: "hosted", Type: domain.RepoTypeHosted}
	proxy := domain.Repository{Name: "proxy", Type: domain.RepoTypeProxy, Upstream: &domain.UpstreamConfig{URL: "https://upstream.test"}}
	group := domain.Repository{Name: "group", Type: domain.RepoTypeGroup}
	payload := []byte("archive payload")
	rel := "@org/demo/-/demo-1.0.0.har"
	meta := "@org/demo"

	for _, invalid := range []string{"../" + rel, strings.Replace(rel, "/", "/../", 1), rel + "\\x", rel + "%252f"} {
		if _, _, err := d.ParsePath(invalid); err == nil {
			t.Fatalf("accepted path %q", invalid)
		}
	}
	if snippets := d.ClientSnippets("https://arka.test", hosted); len(snippets) < 2 || !strings.Contains(snippets[0].Content, "https://arka.test") {
		t.Fatalf("invalid snippets: %+v", snippets)
	}
	plan, err := d.PlanMigrationAsset(spi.RemoteAsset{Path: "/" + rel})
	if err != nil || plan.SkipGenerated || plan.TargetPath == "" {
		t.Fatalf("plan %+v: %v", plan, err)
	}
	rt := &testRuntime{testStorage: &testStorage{data: map[string][]byte{}}, upstream: map[string][]byte{}, members: []domain.Repository{hosted, proxy}}
	call := func(repo domain.Repository, method, path string, body io.Reader, headers http.Header, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "/"+path, body)
		if headers != nil {
			r.Header = headers.Clone()
		}
		w := httptest.NewRecorder()
		d.Serve(w, r, spi.ProtocolRequest{Repository: repo, RelPath: path, BaseURL: "https://arka.test"}, rt)
		if w.Code != want {
			t.Fatalf("%s %s (%s): got %d want %d, %s", method, path, repo.Name, w.Code, want, w.Body.String())
		}
		return w
	}
	if _, err := d.ImportAsset(ctx, rt, hosted, rel, "", bytes.NewReader(payload), strings.Repeat("0", 64)); !domain.IsCode(err, domain.ErrCodeChecksumMismatch) {
		t.Fatalf("bad checksum: %v", err)
	}
	call(hosted, http.MethodPut, rel, bytes.NewReader(payload), nil, http.StatusCreated)
	hostedRead := call(hosted, http.MethodGet, rel, nil, nil, http.StatusOK)
	if !bytes.Equal(hostedRead.Body.Bytes(), payload) {
		t.Fatal("hosted bytes differ")
	}
	call(hosted, http.MethodGet, rel, nil, http.Header{"Range": {"bytes=0-2"}}, http.StatusPartialContent)
	call(hosted, http.MethodGet, rel, nil, http.Header{"If-None-Match": {hostedRead.Header().Get("ETag")}}, http.StatusNotModified)
	call(hosted, http.MethodGet, meta, nil, nil, http.StatusOK)
	if data := call(group, http.MethodGet, rel, nil, nil, http.StatusOK).Body.Bytes(); !bytes.Equal(data, payload) {
		t.Fatal("group bytes differ")
	}
	rt.quarantined = true
	call(group, http.MethodHead, rel, nil, nil, http.StatusForbidden)

	rt.quarantined = false
	rt.denied = true
	call(hosted, http.MethodGet, rel, nil, nil, http.StatusForbidden)
	rt.denied = false
	clear(rt.data)
	rt.upstream[rel] = payload

	if data := call(proxy, http.MethodGet, rel, nil, nil, http.StatusOK).Body.Bytes(); !bytes.Equal(data, payload) {
		t.Fatal("proxy bytes differ")
	}
	clear(rt.upstream)
	call(proxy, http.MethodHead, rel, nil, nil, http.StatusOK)
}

func (s *testStorage) DeleteAsset(_ context.Context, _ domain.Repository, path string) error {
	delete(s.data, path)
	return nil
}

func TestPublishDistTagsAndDelete(t *testing.T) {
	driver := New()
	repo := domain.Repository{Name: "ohpm-hosted", Type: domain.RepoTypeHosted}
	rt := &testRuntime{testStorage: &testStorage{data: map[string][]byte{}}}
	call := func(method, rel, body string, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		driver.Serve(w, httptest.NewRequest(method, "/"+rel, strings.NewReader(body)), spi.ProtocolRequest{
			Repository: repo, RelPath: rel, BaseURL: "https://arka.test",
		}, rt)
		if w.Code != status {
			t.Fatalf("%s %s: %d, %s", method, rel, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	const pkg = "@org/demo"
	const archive = pkg + "/-/demo-1.2.3.har"
	const tag = "-/package/" + pkg + "/dist-tags"
	const publication = `{"name":"@org/demo","versions":{"1.2.3":{"dist":{"tarball":"https://old.test/demo-1.2.3.har"}}},"dist-tags":{"latest":"1.2.3"},"_attachments":{"demo-1.2.3.har":{"data":"YWJj","length":3}}}`
	call(http.MethodPut, pkg, publication, 201)
	if body := call(http.MethodGet, pkg, "", 200); !strings.Contains(body, "https://arka.test/repository/ohpm-hosted/"+archive) || strings.Contains(body, "old.test") {
		t.Fatal(body)
	}
	if body := call(http.MethodGet, archive, "", 200); body != "abc" {
		t.Fatal(body)
	}
	call(http.MethodPut, tag+"/next", `"1.2.3"`, 204)
	if body := call(http.MethodGet, tag+"/next", "", 200); body != `"1.2.3"` {
		t.Fatal(body)
	}
	call(http.MethodDelete, tag+"/next", "", 204)
	call(http.MethodGet, tag+"/next", "", 404)
	call(http.MethodDelete, tag+"/latest", "", 204)
	call(http.MethodGet, tag+"/latest", "", 404)
	call(http.MethodDelete, archive, "", 204)
	call(http.MethodGet, pkg, "", 404)

	const nativePublication = `{"name":"@org/demo","versions":{"1.2.4":{"dist":{"tarball":"https://old.test/@org/demo/-/@org/demo-1.2.4.har"}}},"dist-tags":{"latest":"1.2.4"},"_attachments":{"@org/demo-1.2.4.har":{"data":"YWJj","length":3}}}`
	call(http.MethodPut, pkg, nativePublication, 201)
	if body := call(http.MethodGet, pkg+"/-/demo-1.2.4.har", "", 200); body != "abc" {
		t.Fatal(body)
	}
}

func TestImportedHARMetadata(t *testing.T) {
	driver := New()
	repo := domain.Repository{Name: "ohpm-hosted", Type: domain.RepoTypeHosted}
	rt := &testRuntime{testStorage: &testStorage{data: map[string][]byte{}}}
	const packageName = "@org/demo"
	const version = "1.10.0"
	const archive = packageName + "/-/demo-" + version + ".har"
	manifest := `{
		// Manifest strings can contain comment markers.
		name: '@org/demo',
		version: '1.10.0',
		main: 'Index.ets',
		description: 'It\'s at https://example.test',
		dependencies: {helper: '^2.0.0',},
		_ohpmVersion: '5.0.2',
		dist: {tarball: 'https://untrusted.test/wrong.har'},
	}`
	payload := makeHAR(t, "./package/oh-package.json5", manifest)
	put := func(rel string, data []byte) {
		t.Helper()
		digest := fmt.Sprintf("%x", sha256.Sum256(data))
		if _, err := driver.ImportAsset(t.Context(), rt, repo, rel, "", bytes.NewReader(data), digest); err != nil {
			t.Fatal(err)
		}
	}
	put(archive, payload)
	put(packageName+"/-/demo-1.2.0.har", makeHAR(t, "oh-package.json5", `{name: 'wrong', version: '1.2.0', main: 'wrong'}`))
	put(packageName+"/-/demo-2.0.0-rc.1.har", []byte("legacy archive"))
	call := func(method, rel string, want int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		driver.Serve(w, httptest.NewRequest(method, "/"+rel, nil), spi.ProtocolRequest{
			Repository: repo, RelPath: rel, BaseURL: "https://arka.test",
		}, rt)
		if w.Code != want {
			t.Fatalf("%s %s: %d, %s", method, rel, w.Code, w.Body)
		}
		return w
	}
	w := call(http.MethodGet, packageName, http.StatusOK)
	if w.Header().Get("package-type") != "ohpm" {
		t.Fatalf("missing package type: %v", w.Header())
	}
	doc, err := decodePackument(w.Body.Bytes(), packageName)
	if err != nil || doc.Tags["latest"] != version || len(doc.Versions) != 3 {
		t.Fatalf("packument: %s (%v)", w.Body, err)
	}
	meta := doc.Versions[version]
	var deps map[string]string
	if err := json.Unmarshal(meta["dependencies"], &deps); err != nil || deps["helper"] != "^2.0.0" ||
		string(meta["main"]) != `"Index.ets"` || string(meta["_ohpmVersion"]) != `"5.0.2"` ||
		string(meta["description"]) != `"It's at https://example.test"` || doc.Versions["1.2.0"]["main"] != nil {
		t.Fatalf("manifest: %s", w.Body)
	}
	var dist map[string]string
	if err := json.Unmarshal(meta["dist"], &dist); err != nil || dist["tarball"] != "https://arka.test/repository/ohpm-hosted/"+archive {
		t.Fatalf("dist: %s (%v)", meta["dist"], err)
	}
	if w := call(http.MethodHead, packageName, http.StatusOK); w.Header().Get("package-type") != "ohpm" || w.Body.Len() != 0 {
		t.Fatalf("HEAD response: %v %s", w.Header(), w.Body)
	}
	if w := call(http.MethodGet, archive, http.StatusOK); !bytes.Equal(w.Body.Bytes(), payload) {
		t.Fatal("HAR bytes changed")
	}
	rt.quarantined = true
	call(http.MethodGet, packageName, http.StatusNotFound)
}

func makeHAR(t *testing.T, path, manifest string) []byte {
	t.Helper()
	var data bytes.Buffer
	gz := gzip.NewWriter(&data)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: path, Mode: 0o644, Size: int64(len(manifest))}); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(tw, manifest); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}
