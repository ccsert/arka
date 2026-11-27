package raw

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type rawDownloadRuntime struct {
	spi.Runtime
}

func (rawDownloadRuntime) Authorize(context.Context, domain.Principal, domain.Repository, domain.Permission) error {
	return nil
}

func (rawDownloadRuntime) HeadAsset(context.Context, domain.Repository, string) (domain.Asset, error) {
	return domain.Asset{SHA256: "raw-digest", SHA1: "raw-sha1", SizeBytes: 6, ContentType: "application/octet-stream"}, nil
}

func (r rawDownloadRuntime) GetAsset(ctx context.Context, repo domain.Repository, path string) (domain.Asset, io.ReadCloser, error) {
	asset, _ := r.HeadAsset(ctx, repo, path)
	return asset, io.NopCloser(strings.NewReader("abcdef")), nil
}

type rawPresignRuntime struct {
	rawDownloadRuntime
	optedIn bool
}

func (r *rawPresignRuntime) ServeAsset(w http.ResponseWriter, req *http.Request, repo domain.Repository, path string, opts spi.ServeAssetOptions) error {
	r.optedIn = opts.AllowPresignRedirect
	return spi.ServeAsset(w, req, r.rawDownloadRuntime, repo, path, opts)
}

func TestRawDownloadUsesSharedAssetServing(t *testing.T) {
	rt := &rawPresignRuntime{}
	repo := domain.Repository{Type: domain.RepoTypeHosted}
	for _, tt := range []struct {
		header, value string
		status        int
		body          string
	}{
		{"If-None-Match", `W/"raw-digest"`, http.StatusNotModified, ""},
		{"Range", "bytes=-3", http.StatusPartialContent, "def"},
	} {
		req := httptest.NewRequest(http.MethodGet, "/release.bin", nil)
		req.Header.Set(tt.header, tt.value)
		rec := httptest.NewRecorder()
		New().Serve(rec, req, spi.ProtocolRequest{Repository: repo, RelPath: "release.bin"}, rt)
		if rec.Code != tt.status || rec.Body.String() != tt.body || !rt.optedIn ||
			rec.Header().Get("X-Checksum-Sha1") != "raw-sha1" {
			t.Fatalf("status = %d, body = %q, headers = %v, presign = %v", rec.Code, rec.Body.String(), rec.Header(), rt.optedIn)
		}
	}
}

type rawProxyRuntime struct {
	rawDownloadRuntime
	spi.SmartProxyRuntime
	members []domain.Repository
	err     error
}

func (r rawProxyRuntime) ResolveProxyAsset(context.Context, domain.Repository, string, spi.ProxyCacheOptions) (domain.Asset, bool, error) {
	return domain.Asset{}, false, r.err
}

func (r rawProxyRuntime) ResolveGroupMembers(context.Context, domain.Repository, domain.Principal) ([]domain.Repository, error) {
	return r.members, nil
}

func TestRawProxyErrorStatusAndGroupFallback(t *testing.T) {
	offline := &domain.Error{Code: domain.ErrCodeUpstreamError, Status: http.StatusServiceUnavailable}
	proxy := domain.Repository{Type: domain.RepoTypeProxy}
	hosted := domain.Repository{Type: domain.RepoTypeHosted}
	for _, tc := range []struct {
		name    string
		kind    domain.RepoType
		members []domain.Repository
		err     error
		want    int
	}{
		{"direct miss", domain.RepoTypeProxy, nil, nil, http.StatusNotFound},
		{"direct offline", domain.RepoTypeProxy, nil, offline, http.StatusServiceUnavailable},
		{"direct blocked", domain.RepoTypeProxy, nil, domain.Forbidden("blocked path"), http.StatusForbidden},
		{"group offline", domain.RepoTypeGroup, []domain.Repository{proxy}, offline, http.StatusServiceUnavailable},
		{"group offline fallback", domain.RepoTypeGroup, []domain.Repository{proxy, hosted}, offline, http.StatusOK},
		{"group blocked fallback", domain.RepoTypeGroup, []domain.Repository{proxy, hosted}, domain.Forbidden("blocked path"), http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := rawProxyRuntime{members: tc.members, err: tc.err}
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodGet, "/release.bin", nil)
			New().Serve(w, r, spi.ProtocolRequest{Repository: domain.Repository{Type: tc.kind}, RelPath: "release.bin"}, rt)
			if w.Code != tc.want {
				t.Fatalf("status %d, want %d, body %q", w.Code, tc.want, w.Body.String())
			}
		})
	}
}
