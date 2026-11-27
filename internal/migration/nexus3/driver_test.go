package nexus3

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ccsert/arka/internal/domain"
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
