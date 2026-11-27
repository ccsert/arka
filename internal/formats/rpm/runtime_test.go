package rpm

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type storedAsset struct {
	meta  domain.Asset
	body  []byte
	coord *spi.Coordinate
}

type testRuntime struct {
	assets   map[domain.RepoID]map[string]storedAsset
	upstream map[string][]byte
	fetched  map[string]int
	members  []domain.Repository
	denied   map[domain.RepoID]bool
	block    domain.Permission
}

func newRuntime() *testRuntime {
	return &testRuntime{assets: map[domain.RepoID]map[string]storedAsset{}, upstream: map[string][]byte{},
		fetched: map[string]int{}, denied: map[domain.RepoID]bool{}}
}

func (rt *testRuntime) PutAsset(_ context.Context, r spi.PutAssetRequest) (domain.Asset, error) {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return domain.Asset{}, err
	}
	a := domain.Asset{UpstreamETag: r.UpstreamETag, Path: r.RelPath, RepoID: r.Repository.ID, ContentType: r.ContentType, SizeBytes: int64(len(raw)),
		SHA256: fmt.Sprintf("%x", sha256.Sum256(raw)), SHA1: fmt.Sprintf("%x", sha1.Sum(raw)), MD5: fmt.Sprintf("%x", md5.Sum(raw)),
		UpdatedAt: time.Unix(1_700_000_000, 0)}
	if r.ExpectedSHA256 != "" && r.ExpectedSHA256 != a.SHA256 {
		return domain.Asset{}, domain.ChecksumMismatch("incorrect package hash")
	}
	if rt.assets[r.Repository.ID] == nil {
		rt.assets[r.Repository.ID] = map[string]storedAsset{}
	}
	rt.assets[r.Repository.ID][r.RelPath] = storedAsset{a, raw, r.Coordinate}
	return a, nil
}

func (rt *testRuntime) HeadAsset(_ context.Context, repo domain.Repository, p string) (domain.Asset, error) {
	if a, ok := rt.assets[repo.ID][p]; ok {
		return a.meta, nil
	}
	return domain.Asset{}, domain.NotFound("test asset not found")
}

func (rt *testRuntime) GetAsset(ctx context.Context, repo domain.Repository, p string) (domain.Asset, io.ReadCloser, error) {
	meta, err := rt.HeadAsset(ctx, repo, p)
	if err != nil {
		return meta, nil, err
	}
	return meta, io.NopCloser(bytes.NewReader(rt.assets[repo.ID][p].body)), nil
}

func (rt *testRuntime) DeleteAsset(ctx context.Context, repo domain.Repository, p string) error {
	if _, err := rt.HeadAsset(ctx, repo, p); err != nil {
		return err
	}
	delete(rt.assets[repo.ID], p)
	return nil
}

func (rt *testRuntime) ListAssets(_ context.Context, repo domain.RepoID, prefix string, limit int) ([]domain.Asset, error) {
	var out []domain.Asset
	for p, a := range rt.assets[repo] {
		if strings.HasPrefix(p, prefix) {
			out = append(out, a.meta)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out[:min(len(out), limit)], nil
}

func (rt *testRuntime) ResolveGroupMembers(ctx context.Context, _ domain.Repository, p domain.Principal) ([]domain.Repository, error) {
	var out []domain.Repository
	for _, repo := range rt.members {
		if rt.Authorize(ctx, p, repo, domain.PermRead) == nil {
			out = append(out, repo)
		}
	}
	return out, nil
}

func (rt *testRuntime) FetchUpstream(_ context.Context, _ domain.Repository, p string) (*spi.UpstreamResponse, error) {
	rt.fetched[p]++
	raw, found := rt.upstream[p]
	status := http.StatusOK
	if !found {
		status = http.StatusNotFound
	}
	return &spi.UpstreamResponse{StatusCode: status, ETag: "upstream", Body: io.NopCloser(bytes.NewReader(raw))}, nil
}

func (rt *testRuntime) Authorize(_ context.Context, _ domain.Principal, repo domain.Repository, perm domain.Permission) error {
	if rt.block == perm || rt.denied[repo.ID] {
		return domain.Forbidden("denied for test")
	}
	return nil
}

func (*testRuntime) PublishEvent(context.Context, spi.Event) {}

type presigningRuntime struct{ spi.Runtime }

func (rt presigningRuntime) ServeAsset(w http.ResponseWriter, r *http.Request, repo domain.Repository, p string, opts spi.ServeAssetOptions) error {
	if opts.AllowPresignRedirect {
		if _, err := rt.Runtime.HeadAsset(r.Context(), repo, p); err != nil {
			return err
		}
		http.Redirect(w, r, "https://objects.example/artifact", http.StatusFound)
		return nil
	}
	return spi.ServeAsset(w, r, rt.Runtime, repo, p, opts)
}

func repository(name string, kind domain.RepoType) domain.Repository {
	return domain.Repository{ID: domain.NewRepoID(), Name: name, Type: kind, Online: true}
}

func request(t *testing.T, d *Driver, rt spi.Runtime, repo domain.Repository, method, target string, body []byte, headers http.Header, want int) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, "https://arka.example/"+target, bytes.NewReader(body))
	r.Header = headers
	w := httptest.NewRecorder()
	d.Serve(w, r, spi.ProtocolRequest{Repository: repo, RelPath: strings.TrimPrefix(r.URL.Path, "/"), BaseURL: "https://arka.example",
		Principal: domain.Principal{Authenticated: true}}, rt)
	if w.Code != want {
		t.Fatalf("%s %s: status %d, want %d: %s", method, target, w.Code, want, w.Body.String())
	}
	return w
}
