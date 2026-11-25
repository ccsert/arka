package maven

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func TestParsePath(t *testing.T) {
	d := New()

	clean, coord, err := d.ParsePath("/com/acme/demo/1.2.3/demo-1.2.3.jar")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if clean != "com/acme/demo/1.2.3/demo-1.2.3.jar" {
		t.Fatalf("unexpected clean path: %s", clean)
	}
	if coord == nil || coord.Namespace != "com.acme" || coord.Name != "demo" || coord.Version != "1.2.3" {
		t.Fatalf("unexpected coordinate: %+v", coord)
	}

	// Sidecar checksums should not create standalone coordinates.
	clean2, coord2, err := d.ParsePath("com/acme/demo/1.2.3/demo-1.2.3.jar.sha1")
	if err != nil || clean2 != "com/acme/demo/1.2.3/demo-1.2.3.jar.sha1" || coord2 != nil {
		t.Fatalf("expected nil coordinate for sidecar checksum, got (%q, %+v, %v)", clean2, coord2, err)
	}

	// Path traversal must be rejected.
	if _, _, err := d.ParsePath("com/acme/../secret/1.0/x.jar"); err == nil {
		t.Fatal("expected traversal path to be rejected")
	}
}

type mavenDownloadRuntime struct {
	*mockMavenRuntime
	optedIn []bool
}

func (rt *mavenDownloadRuntime) ServeAsset(w http.ResponseWriter, req *http.Request, repo domain.Repository, path string, opts spi.ServeAssetOptions) error {
	rt.optedIn = append(rt.optedIn, opts.AllowPresignRedirect)
	return spi.ServeAsset(w, req, rt.mockMavenRuntime, repo, path, opts)
}

func TestMavenDownloadValidatorsAndChecksumOffload(t *testing.T) {
	rt := &mavenDownloadRuntime{mockMavenRuntime: newMockMavenRuntime()}
	repo := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeHosted}
	const path = "com/acme/demo/1.0/demo-1.0.jar"
	asset, err := rt.PutAsset(context.Background(), spi.PutAssetRequest{Repository: repo, RelPath: path, Body: strings.NewReader("abcdef")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rt.PutAsset(context.Background(), spi.PutAssetRequest{Repository: repo, RelPath: path + ".sha256", Body: strings.NewReader(asset.SHA256)}); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		path, header, value string
		status              int
		body                string
	}{
		{path, "If-None-Match", `"` + asset.SHA1 + `"`, http.StatusNotModified, ""},
		{path, "Range", "bytes=1-2", http.StatusPartialContent, "bc"},
		{path + ".sha256", "", "", http.StatusOK, asset.SHA256},
		{path + ".sha1", "", "", http.StatusOK, asset.SHA1},
	} {
		req := httptest.NewRequest(http.MethodGet, "/"+tt.path, nil)
		if tt.header != "" {
			req.Header.Set(tt.header, tt.value)
		}
		rec := httptest.NewRecorder()
		New().Serve(rec, req, spi.ProtocolRequest{Repository: repo, RelPath: tt.path}, rt)
		if rec.Code != tt.status || rec.Body.String() != tt.body {
			t.Fatalf("%s: status = %d, body = %q", tt.path, rec.Code, rec.Body.String())
		}
	}
	if got := rt.optedIn; len(got) != 3 || !got[0] || !got[1] || got[2] {
		t.Fatalf("presign opt-in = %v", got)
	}
}
