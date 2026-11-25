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
