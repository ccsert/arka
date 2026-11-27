package conda

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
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
	payload := zipFixture(t)
	rel := "noarch/demo-1.0-0.conda"
	meta := "noarch/repodata.json"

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

func zipFixture(t *testing.T) []byte {
	t.Helper()
	var data bytes.Buffer
	zw := zip.NewWriter(&data)
	w, err := zw.Create("info/index.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(w, `{"name":"demo","version":"1.0","build":"0","subdir":"noarch","depends":["python >=3"]}`); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func TestPackageFormatsAndGeneratedMigrationFiles(t *testing.T) {
	// A tar.bz2 with a single info/index.json, using deterministic fixture bytes.
	const bzipFixture = "QlpoOTFBWSZTWYwGGwoAAJJbiMyAUAf/kyAK93ffagIACAggAIA0QBNTQ0DRk0YgNDNCGA0ZDQYQDQDTQAHeGZmAQGKgQBDVdscDkcwgCBgG9DV+5122wHyfaGmYx6pG8pTjQemeYFy2oBCtBDo566PSO01nKuwSVyv0ArZlQU2lVV+F7ReDC/hqdgaooWx7xdlDu6qIe7D3YSlpOo9kYdVMa9KRouxla/I+A35GtknHPOkiID+LuSKcKEhGAw2FAA=="
	data, err := base64.StdEncoding.DecodeString(bzipFixture)
	if err != nil {
		t.Fatal(err)
	}
	value, err := readIndex(bytes.NewReader(data), int64(len(data)), "linux-64/demo-1.0-h1_2.tar.bz2")
	if err != nil || value.BuildNumber != 2 || len(value.Depends) != 1 {
		t.Fatalf("tar.bz2 index: %+v, %v", value, err)
	}
	var dataZip bytes.Buffer
	writer := zip.NewWriter(&dataZip)
	entry, err := writer.Create("info-demo-1.0-h1_2.tar.zst")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write([]byte{0x28, 0xb5, 0x2f, 0xfd}); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	value, err = readIndex(bytes.NewReader(dataZip.Bytes()), int64(dataZip.Len()), "noarch/demo-1.0-h1_2.conda")
	if err != nil || value.BuildNumber != 2 || value.Name != "demo" || value.Subdir != "noarch" || value.Depends == nil {
		t.Fatalf("zstd filename fallback: %+v, %v", value, err)
	}
	for _, path := range []string{"noarch/repodata.json.zst", "noarch/current_repodata.json.bz2", "channeldata.json"} {
		plan, err := New().PlanMigrationAsset(spi.RemoteAsset{Path: path})
		if err != nil || !plan.SkipGenerated {
			t.Fatalf("%s: %+v, %v", path, plan, err)
		}
	}
}
