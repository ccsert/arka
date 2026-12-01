package npm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"testing/iotest"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const historicalPackument = `{"name":"pkg","versions":{"1.0.0":{"version":"1.0.0"}},"dist-tags":{"latest":"1.0.0"}}`

func npmRequest(d *Driver, rt spi.Runtime, repo domain.Repository, method, rel, query, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/repository/npm/"+rel+query, strings.NewReader(body))
	w := httptest.NewRecorder()
	d.Serve(w, r, spi.ProtocolRequest{Repository: repo, RelPath: rel}, rt)
	return w
}

func npmPublishBody(version string) string {
	return fmt.Sprintf(`{"versions":{%[1]q:{"version":%[1]q}},"dist-tags":{"latest":%[1]q},"_attachments":{"pkg-%[1]s.tgz":{"data":%[2]q}}}`,
		version, base64.StdEncoding.EncodeToString([]byte(version)))
}

func seedPackument(t *testing.T, rt spi.Runtime, repo domain.Repository, path, raw string) {
	t.Helper()
	if _, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{
		Repository: repo, RelPath: path, Body: strings.NewReader(raw),
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPublishStopsOnStoredPackumentFailure(t *testing.T) {
	for _, failure := range []string{"storage", "read", "short read", "invalid JSON", "invalid versions", "oversize"} {
		t.Run(failure, func(t *testing.T) {
			rt := newMockRuntime()
			repo := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeHosted}
			seedPackument(t, rt, repo, "pkg/packument.json", historicalPackument)
			d := New()
			bad := packumentReadFailure{mockRuntime: rt, failure: failure}
			w := npmRequest(d, bad, repo, http.MethodPut, "pkg", "", npmPublishBody("2.0.0"))
			status := http.StatusInternalServerError
			if failure == "storage" || failure == "read" || failure == "short read" {
				status = http.StatusServiceUnavailable
			}
			if w.Code != status {
				t.Fatalf("publish returned %d, body %s", w.Code, w.Body.String())
			}
			if raw, err := d.loadLocalPackument(t.Context(), repo, "pkg", rt); err != nil || string(raw) != historicalPackument {
				t.Fatalf("existing packument changed: %s (%v)", raw, err)
			}
			if _, err := rt.HeadAsset(t.Context(), repo, "pkg/-/pkg-2.0.0.tgz"); !domain.IsCode(err, domain.ErrCodeNotFound) {
				t.Fatalf("new tarball is visible: %v", err)
			}
		})
	}
}

type packumentReadFailure struct {
	*mockRuntime
	failure string
}

func (r packumentReadFailure) GetAsset(ctx context.Context, repo domain.Repository, path string) (domain.Asset, io.ReadCloser, error) {
	asset, reader, err := r.mockRuntime.GetAsset(ctx, repo, path)
	if err != nil || path != "pkg/packument.json" {
		return asset, reader, err
	}
	reader.Close()
	switch r.failure {
	case "storage":
		return asset, nil, domain.StorageError("open old packument", io.ErrClosedPipe)
	case "read":
		return asset, io.NopCloser(io.MultiReader(strings.NewReader(historicalPackument), iotest.ErrReader(io.ErrUnexpectedEOF))), nil
	case "short read":
		return asset, io.NopCloser(strings.NewReader(`{}`)), nil
	case "invalid JSON":
		return asset, io.NopCloser(strings.NewReader(strings.Repeat("{", len(historicalPackument)))), nil
	case "invalid versions":
		raw := `{"versions":[]}` + strings.Repeat(" ", len(historicalPackument)-len(`{"versions":[]}`))
		return asset, io.NopCloser(strings.NewReader(raw)), nil
	default:
		return asset, io.NopCloser(&io.LimitedReader{R: infinitePackumentReader{}, N: maxStoredPackumentBytes + 1}), nil
	}
}

type infinitePackumentReader struct{}

func (infinitePackumentReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

type npmPublicationKey struct{}

type lockedNpmRuntime struct {
	*mockRuntime
	lock sync.Mutex
}

func (r *lockedNpmRuntime) WithRepositoryAssetLock(ctx context.Context, repo domain.RepoID, key string, write func(context.Context) error) error {
	if key != "pkg/packument.json" {
		return domain.InvalidState("incorrect npm lock key")
	}
	r.lock.Lock()
	defer r.lock.Unlock()
	return write(context.WithValue(ctx, npmPublicationKey{}, repo))
}

func (r *lockedNpmRuntime) GetAsset(ctx context.Context, repo domain.Repository, path string) (domain.Asset, io.ReadCloser, error) {
	if ctx.Value(npmPublicationKey{}) != repo.ID {
		return domain.Asset{}, nil, domain.InvalidState("npm read outside publication")
	}
	return r.mockRuntime.GetAsset(ctx, repo, path)
}

func (r *lockedNpmRuntime) PutAsset(ctx context.Context, req spi.PutAssetRequest) (domain.Asset, error) {
	if ctx.Value(npmPublicationKey{}) != req.Repository.ID {
		return domain.Asset{}, domain.InvalidState("npm write outside publication")
	}
	return r.mockRuntime.PutAsset(ctx, req)
}

func TestConcurrentPublishAndDistTagPreserveVersionsAndTag(t *testing.T) {
	d := New()
	rt := &lockedNpmRuntime{mockRuntime: newMockRuntime()}
	repo := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeHosted}
	seedPackument(t, rt.mockRuntime, repo, "pkg/packument.json", historicalPackument)
	requests := []struct{ path, body string }{
		{"pkg", npmPublishBody("2.0.0")},
		{"pkg", npmPublishBody("3.0.0")},
		{"-/package/pkg/dist-tags/stable", `"1.0.0"`},
	}
	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, len(requests))
	for _, req := range requests {
		go func() {
			<-start
			results <- npmRequest(d, rt, repo, http.MethodPut, req.path, "", req.body)
		}()
	}
	close(start)
	for range requests {
		if w := <-results; w.Code != http.StatusOK {
			t.Errorf("update returned %d, body %s", w.Code, w.Body.String())
		}
	}
	raw, err := d.loadLocalPackument(t.Context(), repo, "pkg", rt.mockRuntime)
	var doc struct {
		Versions map[string]json.RawMessage
		DistTags map[string]string `json:"dist-tags"`
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Versions) != 3 || doc.Versions["1.0.0"] == nil || doc.Versions["2.0.0"] == nil ||
		doc.Versions["3.0.0"] == nil || doc.DistTags["stable"] != "1.0.0" {
		t.Fatalf("concurrent update lost a version or tag: %s", raw)
	}
}

type npmSearchPathKey struct{}

type pagedNpmSearchRuntime struct {
	*mockRuntime
	pages int
}

func (r *pagedNpmSearchRuntime) ListAssets(ctx context.Context, id domain.RepoID, prefix string, limit int) ([]domain.Asset, error) {
	assets, err := r.mockRuntime.ListAssets(ctx, id, prefix, 0)
	sort.Slice(assets, func(i, j int) bool { return assets[i].Path < assets[j].Path })
	if limit > 0 {
		assets = assets[:min(limit, len(assets))]
	}
	return assets, err
}

func (r *pagedNpmSearchRuntime) WalkRepositoryAssets(ctx context.Context, id domain.RepoID, prefix string, visit func(domain.Asset) error) error {
	assets, err := r.ListAssets(ctx, id, prefix, 0)
	if err != nil {
		return err
	}
	const pageSize = 200
	for start := 0; start < len(assets); start += pageSize {
		r.pages++
		for _, asset := range assets[start:min(start+pageSize, len(assets))] {
			if err := visit(asset); err != nil {
				return err
			}
		}
	}
	return nil
}

func (*pagedNpmSearchRuntime) ProtocolAssetContext(ctx context.Context, _ domain.Repository, path string) context.Context {
	return context.WithValue(ctx, npmSearchPathKey{}, path)
}

func (*pagedNpmSearchRuntime) ProtocolDiscoveryContext(ctx context.Context) context.Context {
	return ctx
}

func (*pagedNpmSearchRuntime) Authorize(ctx context.Context, _ domain.Principal, _ domain.Repository, _ domain.Permission) error {
	if ctx.Value(npmSearchPathKey{}) == "zzz-hidden/packument.json" {
		return domain.Forbidden("test denies access to hidden package")
	}
	return nil
}

func TestSearchFindsAuthorizedPackageBeyondOldLimit(t *testing.T) {
	rt := &pagedNpmSearchRuntime{mockRuntime: newMockRuntime()}
	repo := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeHosted}
	for n := range 5001 {
		seedPackument(t, rt, repo, fmt.Sprintf("earlier/-/a-%05d.tgz", n), "")
	}
	seedPackument(t, rt, repo, "zzz-hidden/packument.json", `{"name":"zzz-hidden","description":"needle"}`)
	seedPackument(t, rt, repo, "zzz-target/packument.json", `{"name":"zzz-target","description":"needle"}`)
	w := npmRequest(New(), rt, repo, http.MethodGet, "-/v1/search", "?text=needle", "")
	if w.Code != http.StatusOK {
		t.Fatalf("search returned %d, body %s", w.Code, w.Body.String())
	}
	var result npmSearchResponse
	if err := json.NewDecoder(bytes.NewReader(w.Body.Bytes())).Decode(&result); err != nil {
		t.Fatal(err)
	}
	if rt.pages < 26 || result.Total != 1 || len(result.Objects) != 1 || result.Objects[0].Package.Name != "zzz-target" {
		t.Fatalf("search returned %s after %d pages", w.Body.String(), rt.pages)
	}
}
