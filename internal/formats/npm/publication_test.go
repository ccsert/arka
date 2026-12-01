package npm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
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
			if raw, err := readLocalPackument(t.Context(), repo, "pkg/packument.json", rt); err != nil || string(raw) != historicalPackument {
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
	raw, err := readLocalPackument(t.Context(), repo, "pkg/packument.json", rt.mockRuntime)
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

func TestPublishValidatesMetadataBeforeWritingAttachments(t *testing.T) {
	for _, existing := range []bool{false, true} {
		for _, invalid := range []string{
			`"dist-tags":[]`, `"dist-tags":null`, `"dist-tags":{"latest":null}`, `"dist-tags":{"latest":2}`,
			`"versions":[]`, `"versions":null`, `"versions":{"2.0.0":null}`,
		} {
			t.Run(fmt.Sprintf("existing=%t/%s", existing, invalid), func(t *testing.T) {
				rt := newMockRuntime()
				repo := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeHosted}
				if existing {
					seedPackument(t, rt, repo, "pkg/packument.json", historicalPackument)
				}
				body := `{` + invalid + `,"_attachments":{"pkg-2.0.0.tgz":{"data":"dGVzdA=="}}}`
				w := npmRequest(New(), rt, repo, http.MethodPut, "pkg", "", body)
				if w.Code != http.StatusBadRequest {
					t.Fatalf("publish returned %d, body %s", w.Code, w.Body.String())
				}
				assets := rt.assets[repo.ID]
				if existing {
					if len(assets) != 1 || string(assets["pkg/packument.json"].data) != historicalPackument {
						t.Fatalf("invalid request changed stored assets: %v", assets)
					}
				} else if len(assets) != 0 {
					t.Fatalf("invalid request wrote assets: %v", assets)
				}
			})
		}
	}
}

func TestPublishDistTagsRequireExistingVersion(t *testing.T) {
	for _, tc := range []struct {
		name, target string
		existing     bool
		status       int
	}{
		{name: "first publish unknown target", target: "9.9.9", status: http.StatusBadRequest},
		{name: "incremental publish unknown target", target: "9.9.9", existing: true, status: http.StatusBadRequest},
		{name: "incremental publish blank target", target: " ", existing: true, status: http.StatusBadRequest},
		{name: "incremental publish can tag historical version", target: "1.0.0", existing: true, status: http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const packumentPath = "pkg/packument.json"
			rt := newMockRuntime()
			repo := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeHosted}
			if tc.existing {
				seedPackument(t, rt, repo, packumentPath, historicalPackument)
			}
			body := fmt.Sprintf(`{"versions":{"2.0.0":{"version":"2.0.0"}},"dist-tags":{"latest":%q},"_attachments":{"pkg-2.0.0.tgz":{"data":"dGVzdA=="}}}`, tc.target)
			w := npmRequest(New(), rt, repo, http.MethodPut, "pkg", "", body)
			if w.Code != tc.status {
				t.Fatalf("publish returned %d, body %s", w.Code, w.Body.String())
			}

			assets := rt.assets[repo.ID]
			if tc.status == http.StatusOK {
				if len(assets) != 2 || !strings.Contains(string(assets[packumentPath].data), `"latest":"1.0.0"`) {
					t.Fatalf("expected historical version tag and both assets: %v", assets)
				}
			} else if tc.existing {
				if len(assets) != 1 || string(assets[packumentPath].data) != historicalPackument {
					t.Fatalf("invalid publish changed stored assets: %v", assets)
				}
			} else if len(assets) != 0 {
				t.Fatalf("invalid first publish wrote assets: %v", assets)
			}
		})
	}
}
