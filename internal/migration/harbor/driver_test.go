package harbor

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func digest(body string) string { return fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(body))) }

func TestHarborPagedInventoryAndRegistry(t *testing.T) {
	const (
		projectName = "private"
		image       = "team/app"
		fullImage   = projectName + "/" + image
		old         = "2026-11-01T00:00:00Z"
		recent      = "2026-11-03T00:00:00Z"
		config      = "{}"
		layer       = "layer payload"
	)
	configDigest, layerDigest := digest(config), digest(layer)
	child := fmt.Sprintf(`{"schemaVersion":2,"config":{"digest":%q,"size":2},"layers":[{"digest":%q,"size":%d}]}`, configDigest, layerDigest, len(layer))
	childDigest := digest(child)
	index := fmt.Sprintf(`{"schemaVersion":2,"manifests":[{"digest":%q,"size":%d}]}`, childDigest, len(child))
	indexDigest := digest(index)
	referrer := fmt.Sprintf(`{"schemaVersion":2,"subject":{"digest":%q},"layers":[{"digest":%q,"size":%d}]}`, indexDigest, layerDigest, len(layer))
	referrerDigest := digest(referrer)
	manifests := map[string]string{indexDigest: index, childDigest: child, referrerDigest: referrer}
	var challenges, blobs, artifactPage2, repoPage2 atomic.Int64
	const encodedArtifacts = "/api/v2.0/projects/private/repositories/team%252Fapp/artifacts"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, secret, basic := r.BasicAuth()
		authenticated := basic && user == "$robot$project+test" && secret == "secret"
		switch {
		case r.URL.Path == "/api/v2.0/health":
			fmt.Fprint(w, `{"status":"healthy"}`)
		case r.URL.Path == "/api/v2.0/systeminfo":
			fmt.Fprint(w, `{"harbor_version":"v2.14.0"}`)
		case r.URL.Path == "/api/v2.0/users/current":
			if !authenticated {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.WriteHeader(http.StatusPreconditionFailed)
		case !authenticated && strings.HasPrefix(r.URL.Path, "/api/v2.0/"):
			w.WriteHeader(http.StatusUnauthorized)
		case r.URL.Path == "/api/v2.0/projects":
			writeHarborPage(t, w, r, "projects", `{"name":"private","metadata":{"public":"false"}}`, func(i int) string {
				if i == 99 {
					return `{"name":"unknown"}`
				}
				return fmt.Sprintf(`{"name":"public-%d","metadata":{"public":"true"}}`, i)
			})
		case r.URL.Path == "/api/v2.0/projects/private/repositories":
			if r.URL.Query().Get("page") == "2" {
				repoPage2.Add(1)
			}
			writeHarborPage(t, w, r, "repos", `{"name":"private/team/app"}`, func(i int) string {
				return fmt.Sprintf(`{"name":"private/repo%d"}`, i)
			})
		case r.URL.EscapedPath() == encodedArtifacts:
			if r.URL.Query().Get("with_tag") != "true" || r.URL.Query().Get("with_accessory") != "true" {
				t.Error("missing Harbor artifact options")
			}
			if r.URL.Query().Get("page") == "2" {
				artifactPage2.Add(1)
			}
			last := fmt.Sprintf(`{"digest":%q,"push_time":%q,"tags":[{"name":"retagged","push_time":%q},{"name":"old","push_time":%q}],
				"accessories":[{"digest":%q,"creation_time":%q}]}`, indexDigest, old, recent, old, referrerDigest, recent)
			writeHarborPage(t, w, r, "artifacts", last, func(i int) string {
				return fmt.Sprintf(`{"digest":"sha256:%064x","push_time":%q}`, i, old)
			})
		case strings.HasPrefix(r.URL.Path, "/api/v2.0/projects/private/repositories/repo"):
			fmt.Fprint(w, `[]`)
		case r.URL.Path == "/v2/token":
			if !authenticated || r.URL.Query().Get("scope") != "repository:"+fullImage+":pull" ||
				r.URL.Query().Get("service") != "harbor-registry" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			challenges.Add(1)
			fmt.Fprint(w, `{"access_token":"scoped-token"}`)
		case strings.HasPrefix(r.URL.Path, "/v2/"+fullImage+"/"):
			if r.Header.Get("Authorization") != "Bearer scoped-token" {
				w.Header().Set("WWW-Authenticate", `Bearer realm="/v2/token",service="harbor-registry",scope="repository:`+fullImage+`:pull"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			path := strings.TrimPrefix(r.URL.Path, "/v2/"+fullImage+"/")
			switch {
			case strings.HasPrefix(path, "manifests/"):
				if !strings.Contains(r.Header.Get("Accept"), "application/vnd.oci.image.index.v1+json") {
					t.Error("missing OCI index media type")
				}
				body, ok := manifests[strings.TrimPrefix(path, "manifests/")]
				if !ok {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
				fmt.Fprint(w, body)
			case path == "blobs/"+layerDigest:
				blobs.Add(1)
				fmt.Fprint(w, layer)
			case path == "blobs/"+configDigest:
				blobs.Add(1)
				fmt.Fprint(w, config)
			default:
				http.NotFound(w, r)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	src := domain.MigrationSource{BaseURL: srv.URL, Username: "$robot$project+test", Password: "secret"}
	d := New()
	report, err := d.Preflight(t.Context(), src)
	if err != nil || report.RepositorySettingsReadable || len(report.Warnings) != 1 || !report.RepositoriesReadable || report.Version != "v2.14.0" || report.HostedCount != 101 {
		t.Fatalf("preflight %+v %v", report, err)
	}
	first, unknown, last := report.Repositories[0], report.Repositories[99], report.Repositories[100]
	if first.Public == nil || !*first.Public || unknown.Public == nil || *unknown.Public || last.Public == nil || *last.Public || last.Format != "oci" || last.Type != "hosted" {
		t.Fatalf("project visibility and type: %+v %+v", first, last)
	}
	since, err := time.Parse(time.RFC3339, recent)
	if err != nil {
		t.Fatal(err)
	}
	delta, err := d.ListAssetsSince(t.Context(), src, projectName, "", &since)
	if err != nil || len(delta.Items) != 6 || artifactPage2.Load() != 1 || repoPage2.Load() != 1 || challenges.Load() != 1 || blobs.Load() != 0 {
		t.Fatalf("incremental inventory: %+v %v, pages: %d/%d, exchanges: %d, blobs: %d", delta, err,
			repoPage2.Load(), artifactPage2.Load(), challenges.Load(), blobs.Load())
	}
	for _, a := range delta.Items {
		if strings.HasSuffix(a.Path, "/old") {
			t.Fatal("old tag included in incremental listing")
		}
		body, _, err := d.DownloadAsset(t.Context(), src, a)
		if err != nil {
			t.Fatalf("open %s: %v", a.Path, err)
		}
		got, err := io.ReadAll(body)
		body.Close()
		if err != nil || "sha256:"+a.SHA256 != digest(string(got)) {
			t.Fatalf("stream digest for %s: %q %v", a.Path, got, err)
		}
	}
	if blobs.Load() != 2 {
		t.Fatalf("downloaded blob count %d", blobs.Load())
	}
	src.Password = "wrong"
	if err := d.TestConnection(t.Context(), src); err == nil {
		t.Fatal("public health and system information masked invalid credentials")
	}
}

func writeHarborPage(t *testing.T, w http.ResponseWriter, r *http.Request, name, last string, build func(int) string) {
	t.Helper()
	w.Header().Set("X-Total-Count", "101")
	q := r.URL.Query()
	if q.Get("page_size") != "100" {
		t.Errorf("%s: invalid page size %q", name, q.Get("page_size"))
	}
	switch q.Get("page") {
	case "1":
		items := make([]json.RawMessage, 100)
		for i := range items {
			items[i] = json.RawMessage(build(i))
		}
		if err := json.NewEncoder(w).Encode(items); err != nil {
			t.Error(err)
		}
	case "2":
		fmt.Fprintf(w, "[%s]", last)
	default:
		t.Errorf("%s: invalid page %q", name, q.Get("page"))
		w.WriteHeader(http.StatusBadRequest)
	}
}

func TestRejectExternalTokenRealmAndPartialBlob(t *testing.T) {
	external := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("sent an authentication request to a cross-origin token realm")
	}))
	defer external.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer api-token" {
			t.Error("missing configured bearer token")
		}
		if r.URL.Path == "/v2/partial" {
			w.WriteHeader(http.StatusPartialContent)
			return
		}
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm=%q,service="harbor-registry"`, external.URL))
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	src := domain.MigrationSource{BaseURL: srv.URL, BearerToken: "api-token"}
	for _, path := range []string{"/v2/challenge", "/v2/partial"} {
		if _, _, err := New().DownloadAsset(t.Context(), src, spi.RemoteAsset{DownloadURL: srv.URL + path}); err == nil {
			t.Fatalf("accepted %s", path)
		}
	}
}

type harborRoundTripper func(*http.Request) (*http.Response, error)

func (f harborRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRejectPlaintextCredentialsAndTokenRealm(t *testing.T) {
	d := New()
	transport := harborRoundTripper(func(*http.Request) (*http.Response, error) {
		t.Error("made a plaintext network request")
		return nil, fmt.Errorf("unexpected request")
	})
	d.api.Transport, d.download.Transport = transport, transport
	src := domain.MigrationSource{BaseURL: "http://registry.example", Username: "robot", Password: "fixture-secret"}
	if _, err := d.Preflight(t.Context(), src); !domain.IsCode(err, domain.ErrCodeInvalidInput) {
		t.Fatalf("management credentials: %v", err)
	}
	asset := spi.RemoteAsset{DownloadURL: src.BaseURL + "/v2/project/image/blobs/digest"}
	if _, _, err := d.DownloadAsset(t.Context(), src, asset); !domain.IsCode(err, domain.ErrCodeInvalidInput) {
		t.Fatalf("registry credentials: %v", err)
	}
	if _, err := d.exchange(t.Context(), src, []string{`Bearer realm="http://registry.example/service/token"`}); !domain.IsCode(err, domain.ErrCodeInvalidInput) {
		t.Fatalf("plaintext same-origin bearer realm: %v", err)
	}
	if _, _, err := d.pull(t.Context(), domain.MigrationSource{BaseURL: src.BaseURL}, d.download, asset.DownloadURL, "", "scoped-token"); !domain.IsCode(err, domain.ErrCodeInvalidInput) {
		t.Fatalf("registry bearer credentials: %v", err)
	}
}
