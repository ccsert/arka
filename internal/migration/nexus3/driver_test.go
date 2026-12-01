package nexus3

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func TestNexus3DiscoveryAndPagination(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/service/rest/v1/status":
			w.WriteHeader(http.StatusOK)
		case "/service/rest/v1/repositories":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"name": "maven-releases", "format": "maven2", "type": "hosted", "url": srv.URL + "/repository/maven-releases"},
				{"name": "raw-internal", "format": "raw", "type": "hosted", "url": srv.URL + "/repository/raw-internal"},
				{"name": "docker-hosted", "format": "docker", "type": "hosted", "url": srv.URL + "/repository/docker-hosted"},
			})
		case "/service/rest/v1/assets":
			tok := r.URL.Query().Get("continuationToken")
			if tok == "" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"items": []map[string]any{
						{
							"path":        "com/acme/app/1.0.0/app-1.0.0.jar",
							"downloadUrl": srv.URL + "/repository/maven-releases/com/acme/app/1.0.0/app-1.0.0.jar",
							"contentType": "application/java-archive",
							"fileSize":    11,
							"checksum":    map[string]string{"sha256": "abc"},
						},
					},
					"continuationToken": "page2",
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items":             []map[string]any{},
				"continuationToken": "",
			})
		case "/repository/maven-releases/com/acme/app/1.0.0/app-1.0.0.jar":
			_, _ = w.Write([]byte("jar-content"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	drv := New()
	src := domain.MigrationSource{BaseURL: srv.URL, Username: "admin", Password: "secret"}

	if err := drv.TestConnection(context.Background(), src); err != nil {
		t.Fatalf("test connection failed: %v", err)
	}
	repos, err := drv.ListRepositories(context.Background(), src)
	if err != nil || len(repos) != 3 {
		t.Fatalf("expected 3 repos, got %d (%v)", len(repos), err)
	}
	if repos[0].Format != "maven" || repos[1].Format != "raw" || repos[2].Format != "oci" {
		t.Fatalf("unexpected format normalization: %+v", repos)
	}

	page1, err := drv.ListAssets(context.Background(), src, "maven-releases", "")
	if err != nil || len(page1.Items) != 1 || page1.ContinuationToken != "page2" {
		t.Fatalf("unexpected page1: %+v (%v)", page1, err)
	}
	rc, _, err := drv.DownloadAsset(context.Background(), src, page1.Items[0])
	if err != nil {
		t.Fatalf("download failed: %v", err)
	}
	defer rc.Close()
	data, _ := io.ReadAll(rc)
	if string(data) != "jar-content" {
		t.Fatalf("unexpected downloaded bytes: %q", string(data))
	}
}

func TestRepositorySettingsForbiddenFallback(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/service/rest/v1/status":
			w.WriteHeader(http.StatusNoContent)
		case "/service/rest/v1/repositories":
			_, _ = io.WriteString(w, `[{"name":"proxy","format":"raw","type":"proxy"}]`)
		case "/service/rest/v1/repositorySettings":
			w.WriteHeader(http.StatusForbidden)
		case "/service/rest/v1/security/roles":
			_, _ = io.WriteString(w, "[]")
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	driver := New()
	src := domain.MigrationSource{BaseURL: server.URL}
	repos, err := driver.ListRepositories(t.Context(), src)
	if err != nil || len(repos) != 1 || repos[0].Name != "proxy" || repos[0].UpstreamURL != "" {
		t.Fatalf("unexpected fallback inventory: %+v, %v", repos, err)
	}
	report, err := driver.Preflight(t.Context(), src)
	if err != nil || !report.Reachable || !report.RepositoriesReadable || report.RepositorySettingsReadable ||
		!report.SecurityAPIReadable || report.ProxyCount != 1 || report.SupportedCount != 1 || len(report.Warnings) != 2 {
		t.Fatalf("unexpected preflight: %+v, %v", report, err)
	}
}

func TestAssetListingDistinguishesMissingItemsFromEmptyPage(t *testing.T) {
	for _, test := range []struct {
		name, body, next string
		missing          bool
	}{
		{name: "empty array", body: `{"items":[],"continuationToken":null}`},
		{name: "absent field", body: `{"continuationToken":"later"}`, missing: true},
		{name: "null items", body: `{"items":null,"continuationToken":null}`, missing: true},
		{name: "missing token", body: `{"items":[]}`, missing: true},
		{name: "empty token", body: `{"items":[],"continuationToken":""}`},
		{name: "valid next token", body: `{"items":[],"continuationToken":"next"}`, next: "next"},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, test.body)
			}))
			defer server.Close()
			got, err := New().ListAssets(t.Context(), domain.MigrationSource{BaseURL: server.URL}, "legacy", "")
			if (err != nil) != test.missing || got.InventoryMissing != test.missing || len(got.Items) != 0 || got.ContinuationToken != test.next {
				t.Fatalf("page = %+v, err = %v", got, err)
			}
			if (got.Items == nil) != test.missing {
				t.Fatalf("items = %#v", got.Items)
			}
		})
	}
}

func TestRepositoryDiscoveryReadsNestedGroupsFromTypedSettings(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/service/rest/v1/repositories":
			_, _ = io.WriteString(w, `[
				{"name":"outer","format":"maven2","type":"group"},
				{"name":"inner","format":"maven2","type":"group"},
				{"name":"a","format":"maven2","type":"hosted"},
				{"name":"b","format":"maven2","type":"hosted"}
			]`)
		case "/service/rest/v1/repositories/maven/group/outer":
			_, _ = io.WriteString(w, `{"name":"outer","group":{"memberNames":["inner","b"]}}`)
		case "/service/rest/v1/repositories/maven/group/inner":
			_, _ = io.WriteString(w, `{"name":"inner","group":{"memberNames":["b","a"]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	repos, err := New().ListRepositories(t.Context(), domain.MigrationSource{BaseURL: server.URL})
	if err != nil || len(repos) != 4 || !slices.Equal(repos[0].MemberNames, []string{"inner", "b"}) ||
		!slices.Equal(repos[1].MemberNames, []string{"b", "a"}) {
		t.Fatalf("repositories = %+v, err = %v", repos, err)
	}
}

func TestDownloadAssetRejectsPartialResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Range", "bytes 0-2/6")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = io.WriteString(w, "abc")
	}))
	defer server.Close()
	body, _, err := New().DownloadAsset(t.Context(), domain.MigrationSource{BaseURL: server.URL}, spi.RemoteAsset{DownloadURL: server.URL})
	if body != nil {
		_ = body.Close()
		t.Fatal("partial response exposed a readable asset stream")
	}
	if !domain.IsCode(err, domain.ErrCodeUpstreamError) {
		t.Fatalf("expected upstream error, got %v", err)
	}
}

func TestListAssetsPreservesFileSizePresence(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"items":[{"path":"empty","fileSize":0},{"path":"unknown"},{"path":"one","fileSize":1}],"continuationToken":null}`)
	}))
	defer server.Close()
	page, err := New().ListAssets(t.Context(), domain.MigrationSource{BaseURL: server.URL}, "legacy", "")
	if err != nil || len(page.Items) != 3 {
		t.Fatalf("page = %+v, err = %v", page, err)
	}
	empty, unknown, one := page.Items[0], page.Items[1], page.Items[2]
	if !empty.SizeKnown || empty.SizeBytes != 0 || unknown.SizeKnown || unknown.SizeBytes != 0 || !one.SizeKnown || one.SizeBytes != 1 {
		t.Fatalf("unexpected size metadata: %+v", page.Items)
	}
}
