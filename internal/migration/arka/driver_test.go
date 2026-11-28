package arka

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/pkg/api"
)

func TestRemoteRegistryDiscoveryAndAssetPagination(t *testing.T) {
	const sourceVersion = "1.0.0-rc.2"
	var offsets []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/health" && r.URL.Path != "/api/v1/auth/login" && r.Header.Get("Authorization") != "Bearer source-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		var result any
		switch r.URL.Path {
		case "/api/v1/health":
			result = api.HealthResponse{Status: "ok"}
		case "/api/v1/auth/login":
			var in api.LoginRequest
			if json.NewDecoder(r.Body).Decode(&in) != nil || in.Username != "admin" || in.Password != "password" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			result = api.LoginResponse{Token: "source-token"}
		case "/api/v1/auth/me":
			result = api.CurrentPrincipal{Authenticated: true}
		case "/api/v1/ready":
			result = api.ReadinessResponse{Status: "ready", Version: sourceVersion}
		case "/api/v1/formats":
			result = api.FormatList{}
		case "/api/v1/repositories":
			result = api.RepositoryList{Total: 3, Items: []api.Repository{
				{ID: "store-id", Name: "store", Format: "raw", Type: "hosted", Online: true},
				{ID: "proxy-id", Name: "proxy", Format: "raw", Type: "proxy", Upstream: &api.UpstreamConfigView{URL: "https://upstream.example"}},
				{Name: "group", Format: "raw", Type: "group", MemberIDs: []string{"proxy-id", "store-id"}},
			}}
		case "/api/v1/repositories/store-id/assets":
			if r.URL.Query().Get("limit") != "200" {
				t.Errorf("page query: %s", r.URL.RawQuery)
			}
			offset := r.URL.Query().Get("offset")
			offsets = append(offsets, offset)
			if offset == "0" {
				assets := make([]api.Asset, 200)
				assets[0] = api.Asset{Path: "dir/a b?#%.bin", DownloadURL: "https://advertised.example/repository/store/dir/a", ContentType: "application/octet-stream",
					SizeBytes: 7, SHA256: "sha256", SHA1: "sha1", MD5: "md5"}
				result = api.AssetList{Items: assets, Total: 201}
			} else {
				result = api.AssetList{Items: []api.Asset{{Path: "last"}}, Total: 201}
			}
		default:
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(result)
	}))
	defer server.Close()

	driver := New()
	source := domain.MigrationSource{BaseURL: server.URL, Username: "admin", Password: "password"}
	if err := driver.TestConnection(t.Context(), source); err != nil {
		t.Fatal(err)
	}
	report, err := driver.Preflight(t.Context(), source)
	if err != nil || !report.Reachable || report.Server != "Arka" || report.Version != sourceVersion ||
		!report.RepositorySettingsReadable || report.HostedCount != 1 || report.ProxyCount != 1 || report.GroupCount != 1 {
		t.Fatalf("preflight: %+v, %v", report, err)
	}
	repos, err := driver.ListRepositories(t.Context(), source)
	if err != nil || len(repos) != 3 || repos[0].RawFormat != "raw" || !repos[0].Online ||
		repos[1].UpstreamURL != "https://upstream.example" || !slices.Equal(repos[2].MemberNames, []string{"proxy", "store"}) {
		t.Fatalf("repositories: %+v, %v", repos, err)
	}
	source.BearerToken = "source-token"
	page, err := driver.ListAssets(t.Context(), source, "store", "")
	if err != nil || len(page.Items) != 200 || page.ContinuationToken != "200" {
		t.Fatalf("first page: token %q, %v", page.ContinuationToken, err)
	}
	asset := page.Items[0]
	if asset.Path != "dir/a b?#%.bin" || asset.SizeBytes != 7 || asset.SHA256 != "sha256" || asset.SHA1 != "sha1" || asset.MD5 != "md5" ||
		asset.DownloadURL != server.URL+"/repository/store/dir/a%20b%3F%23%25.bin" || asset.ContentType != "application/octet-stream" {
		t.Fatalf("mapped asset: %+v", asset)
	}
	page, err = driver.ListAssets(t.Context(), source, "store", page.ContinuationToken)
	if err != nil || len(page.Items) != 1 || page.Items[0].Path != "last" || page.ContinuationToken != "" || !slices.Equal(offsets, []string{"0", "200"}) {
		t.Fatalf("last page: %+v, offsets %v, %v", page, offsets, err)
	}
	if _, err := driver.ListAssets(t.Context(), source, "store", "-1"); !domain.IsCode(err, domain.ErrCodeInvalidInput) {
		t.Fatalf("invalid continuation token: %v", err)
	}
}

func TestDownloadCredentialsAndPresignedRedirect(t *testing.T) {
	blob := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("received source credentials on object-storage origin")
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = io.WriteString(w, "payload")
	}))
	defer blob.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		username, password, basic := r.BasicAuth()
		if r.Header.Get("Authorization") != "Bearer source-token" && (!basic || username != "admin" || password != "password") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/repository/store/") {
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, blob.URL, http.StatusTemporaryRedirect)
	}))
	defer source.Close()

	driver := New()
	for _, src := range []domain.MigrationSource{
		{BaseURL: source.URL, Username: "admin", Password: "password"},
		{BaseURL: source.URL, BearerToken: "source-token"},
	} {
		body, contentType, err := driver.DownloadAsset(t.Context(), src, spi.RemoteAsset{DownloadURL: source.URL + "/repository/store/file"})
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(body)
		body.Close()
		if err != nil || string(data) != "payload" || contentType != "application/octet-stream" {
			t.Fatalf("download = %q, %q, %v", data, contentType, err)
		}
		if _, _, err := driver.DownloadAsset(t.Context(), src, spi.RemoteAsset{DownloadURL: blob.URL}); !domain.IsCode(err, domain.ErrCodeInvalidInput) {
			t.Fatalf("direct download off source origin: %v", err)
		}
	}
}
