package huggingface

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type testAsset struct {
	asset domain.Asset
	raw   []byte
}

type testRuntime struct {
	assets       map[domain.RepoID]map[string]testAsset
	upstream     map[string][]byte
	members      []domain.Repository
	denied       map[domain.RepoID]bool
	deref        []spi.ProxyCacheOptions
	coordinate   *spi.Coordinate
	writeOptions spi.ServeAssetOptions
}

func newRuntime() *testRuntime {
	return &testRuntime{assets: make(map[domain.RepoID]map[string]testAsset),
		upstream: make(map[string][]byte), denied: make(map[domain.RepoID]bool)}
}

func (rt *testRuntime) PutAsset(_ context.Context, req spi.PutAssetRequest) (domain.Asset, error) {
	raw, err := io.ReadAll(req.Body)
	if err != nil {
		return domain.Asset{}, err
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(raw))
	if req.ExpectedSHA256 != "" && req.ExpectedSHA256 != hash {
		return domain.Asset{}, domain.ChecksumMismatch("unexpected checksum")
	}
	asset := domain.Asset{RepoID: req.Repository.ID, Path: req.RelPath, SizeBytes: int64(len(raw)),
		SHA256: hash, SHA1: fmt.Sprintf("%x", sha1.Sum(raw)), ContentType: req.ContentType, UpdatedAt: time.Unix(1700000000, 0)}
	if rt.assets[req.Repository.ID] == nil {
		rt.assets[req.Repository.ID] = make(map[string]testAsset)
	}
	rt.assets[req.Repository.ID][req.RelPath] = testAsset{asset, raw}
	rt.coordinate = req.Coordinate
	return asset, nil
}

func (rt *testRuntime) GetAsset(ctx context.Context, repo domain.Repository, path string) (domain.Asset, io.ReadCloser, error) {
	asset, err := rt.HeadAsset(ctx, repo, path)
	if err != nil {
		return domain.Asset{}, nil, err
	}
	return asset, io.NopCloser(bytes.NewReader(rt.assets[repo.ID][path].raw)), nil
}

func (rt *testRuntime) HeadAsset(_ context.Context, repo domain.Repository, path string) (domain.Asset, error) {
	if object, ok := rt.assets[repo.ID][path]; ok {
		return object.asset, nil
	}
	return domain.Asset{}, domain.NotFound("test asset not found")
}

func (rt *testRuntime) DeleteAsset(ctx context.Context, repo domain.Repository, path string) error {
	if _, err := rt.HeadAsset(ctx, repo, path); err != nil {
		return err
	}
	delete(rt.assets[repo.ID], path)
	return nil
}

func (rt *testRuntime) ListAssets(_ context.Context, id domain.RepoID, prefix string, limit int) ([]domain.Asset, error) {
	var out []domain.Asset
	for key, data := range rt.assets[id] {
		if strings.HasPrefix(key, prefix) {
			out = append(out, data.asset)
		}
	}
	slices.SortFunc(out, func(a, b domain.Asset) int { return strings.Compare(a.Path, b.Path) })
	return out[:min(len(out), limit)], nil
}

func (rt *testRuntime) ResolveGroupMembers(_ context.Context, _ domain.Repository, _ domain.Principal) ([]domain.Repository, error) {
	return slices.DeleteFunc(slices.Clone(rt.members), func(repo domain.Repository) bool { return rt.denied[repo.ID] }), nil
}

func (rt *testRuntime) FetchUpstream(_ context.Context, _ domain.Repository, path string) (*spi.UpstreamResponse, error) {
	raw, ok := rt.upstream[path]
	if !ok {
		return &spi.UpstreamResponse{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(""))}, nil
	}
	return &spi.UpstreamResponse{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(raw))}, nil
}

func (rt *testRuntime) FetchUpstreamWithOptions(ctx context.Context, repo domain.Repository, path string, _ spi.UpstreamFetchOptions) (*spi.UpstreamResponse, error) {
	return rt.FetchUpstream(ctx, repo, path)
}

type bareRuntime struct{ spi.Runtime }

func (rt *testRuntime) ResolveProxyAsset(ctx context.Context, repo domain.Repository, path string, opts spi.ProxyCacheOptions) (domain.Asset, bool, error) {
	rt.deref = append(rt.deref, opts)
	return spi.ResolveProxyAsset(ctx, bareRuntime{rt}, repo, path, opts)
}

func (rt *testRuntime) ServeAsset(w http.ResponseWriter, r *http.Request, repo domain.Repository, path string, opts spi.ServeAssetOptions) error {
	rt.writeOptions = opts
	return spi.ServeAsset(w, r, bareRuntime{rt}, repo, path, opts)
}

func (rt *testRuntime) Authorize(_ context.Context, p domain.Principal, repo domain.Repository, perm domain.Permission) error {
	if rt.denied[repo.ID] || (perm == domain.PermWrite && !p.Authenticated) {
		return domain.Forbidden("test repository access denied")
	}
	return nil
}

func (*testRuntime) PublishEvent(context.Context, spi.Event) {}

func testRepo(name string, kind domain.RepoType) domain.Repository {
	return domain.Repository{ID: domain.NewRepoID(), Name: name, Type: kind}
}

func request(t *testing.T, rt *testRuntime, repo domain.Repository, method, path string, body io.Reader, auth bool, status int, h ...string) *httptest.ResponseRecorder {
	t.Helper()
	root := "https://arka.test/repository/" + repo.Name + "/"
	r := httptest.NewRequest(method, root+path, body)
	for i := 0; i < len(h); i += 2 {
		r.Header.Set(h[i], h[i+1])
	}
	w := httptest.NewRecorder()
	req := spi.ProtocolRequest{Repository: repo, RelPath: strings.TrimPrefix(r.URL.Path, "/repository/"+repo.Name+"/"),
		Principal: domain.Principal{Authenticated: auth, Username: "ci"}, BaseURL: "https://arka.test"}
	New().Serve(w, r, req, rt)
	if w.Code != status {
		t.Fatalf("%s %s returned %d, want %d: %s", method, path, w.Code, status, w.Body)
	}
	return w
}
