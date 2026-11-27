package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/events"
	"github.com/ccsert/arka/internal/formats/maven"
	"github.com/ccsert/arka/internal/formats/oci"
	"github.com/ccsert/arka/internal/formats/raw"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/spi"
	s3store "github.com/ccsert/arka/internal/storage/s3"
	"github.com/ccsert/arka/internal/store/postgres"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestLivePostgresRustFSV02Performance(t *testing.T) {
	dbURL := strings.TrimSpace(os.Getenv("ARKA_E2E_DATABASE_URL"))
	endpoint := strings.TrimSpace(os.Getenv("ARKA_TEST_S3_ENDPOINT"))
	if dbURL == "" || (endpoint == "" && os.Getenv("ARKA_TEST_S3_ACCESS_KEY") == "" && os.Getenv("ARKA_TEST_S3_SECRET_KEY") == "") {
		t.Skip("set ARKA_E2E_DATABASE_URL and ARKA_TEST_S3_ENDPOINT (or S3 credentials) to run the PostgreSQL + RustFS suite")
	}
	if endpoint == "" {
		endpoint = "http://127.0.0.1:9000"
	}
	s3URL, err := url.Parse(endpoint)
	if err != nil || s3URL.Host == "" {
		t.Fatal("invalid RustFS endpoint")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	unique := strconv.FormatInt(time.Now().UnixNano(), 36)
	// Isolate fixtures from the database's existing repositories and default pool.
	adminDB, err := postgres.Open(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer adminDB.Close()
	schema := "v02_" + unique
	if _, err := adminDB.Pool().Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := adminDB.Pool().Exec(cleanup, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	isolated, err := url.Parse(dbURL)
	if err != nil {
		t.Fatal(err)
	}
	query := isolated.Query()
	query.Set("search_path", schema+",public")
	isolated.RawQuery = query.Encode()
	pg, err := postgres.Open(ctx, isolated.String())
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()
	if err := pg.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	accessKey, secretKey := os.Getenv("ARKA_TEST_S3_ACCESS_KEY"), os.Getenv("ARKA_TEST_S3_SECRET_KEY")
	if accessKey == "" {
		accessKey = "arka-rustfs"
	}
	if secretKey == "" {
		secretKey = "arka-rustfs-dev-password"
	}
	bucket := "arka-v02-e2e"
	autoCreate := true
	cfg, err := json.Marshal(s3store.Config{
		Endpoint: endpoint, Region: "us-east-1", Bucket: bucket, PathStyle: true,
		AccessKey: accessKey, SecretKey: secretKey, AutoCreateBucket: &autoCreate,
	})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pg.EnsureDefaultPool(ctx, domain.StoragePool{Name: "default", Driver: "s3", Config: cfg, IsDefault: true})
	if err != nil {
		t.Fatal(err)
	}
	blobRegistry := spi.NewBlobStoreRegistry()
	blobRegistry.MustRegister("s3", s3store.Factory)
	blobs, err := blobRegistry.Build(ctx, pool.Driver, pool.Config)
	if err != nil {
		t.Fatal(err)
	}
	removeBlob := func(payload string) {
		t.Cleanup(func() {
			cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := blobs.Delete(cleanup, sha256Hex([]byte(payload))); err != nil {
				t.Error(err)
			}
		})
	}
	formats := spi.NewFormatRegistry()
	formats.MustRegister(raw.New())
	formats.MustRegister(maven.New())
	formats.MustRegister(oci.New())
	kernel := core.NewKernel(core.KernelOptions{
		Store: pg, Formats: formats, BlobStores: blobRegistry, Events: events.NewBus(),
		Auth:          auth.NewService(pg, "v02-e2e-signing-key", time.Hour),
		DefaultPoolID: pool.ID, DefaultBlobStore: blobs,
		Presign: core.PresignConfig{Enabled: true, TTL: 2 * time.Minute, MinBytes: 0},
	})
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := kernel.Shutdown(cleanup); err != nil {
			t.Error(err)
		}
	}()
	if err := kernel.BootstrapAdmin(ctx, "admin", "v02-e2e-password"); err != nil {
		t.Fatal(err)
	}
	staticToken := "v02-metrics-static-token"
	server := httptest.NewServer(httpapi.NewServer(httpapi.ServerOptions{
		Kernel: kernel, Enterprise: pg, MetricsAuthToken: staticToken,
	}).Handler())
	defer server.Close()
	cli := client.New(server.URL, "")
	login, err := cli.Login(ctx, api.LoginRequest{Username: "admin", Password: "v02-e2e-password"})
	if err != nil {
		t.Fatal(err)
	}
	cli.Token = login.Token
	follow := *server.Client()
	follow.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > 1 {
			return fmt.Errorf("unexpected redirect chain")
		}
		if req.URL.Host != via[0].URL.Host {
			req.Header.Del("Authorization")
		}
		return nil
	}
	noRedirect := follow
	noRedirect.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }

	create := func(t *testing.T, req api.CreateRepositoryRequest) {
		t.Helper()
		if _, err := cli.CreateRepository(ctx, req); err != nil {
			t.Fatal(err)
		}
	}
	do := func(t *testing.T, httpClient *http.Client, method, path, token, payload string, headers http.Header, status int) (*http.Response, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, server.URL+path, strings.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		if headers != nil {
			req.Header = headers.Clone()
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != status {
			t.Fatalf("%s %s = %d, want %d: %s", method, path, resp.StatusCode, status, body)
		}
		return resp, string(body)
	}

	rawPath := "/repository/raw-private/large.bin"
	rawPayload := "0123456789abcdefghijklmnopqrstuvwxyz-" + unique
	t.Run("presign_and_private_repository", func(t *testing.T) {
		before, err := cli.GetObservabilityStatus(ctx)
		if err != nil {
			t.Fatal(err)
		}
		do(t, &follow, http.MethodPost, "/api/v1/users", cli.Token,
			`{"username":"no-grants","role":"member","password":"v02-member-password"}`,
			http.Header{"Content-Type": {"application/json"}}, http.StatusCreated)
		member, err := cli.Login(ctx, api.LoginRequest{Username: "no-grants", Password: "v02-member-password"})
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"raw", "maven", "oci"} {
			t.Run(name, func(t *testing.T) {
				repo := name + "-private"
				create(t, api.CreateRepositoryRequest{Name: repo, Format: name, Type: "hosted"})
				payload := rawPayload
				path := rawPath
				var err error
				switch name {
				case "raw":
					err = cli.UploadAsset(ctx, repo, "large.bin", strings.NewReader(payload), "application/octet-stream")
				case "maven":
					asset := "dev/arka/performance/1.0.0/performance-1.0.0.jar"
					path = "/repository/" + repo + "/" + asset
					payload = "maven-" + unique
					err = cli.UploadAsset(ctx, repo, asset, strings.NewReader(payload), "application/java-archive")
				case "oci":
					payload = "oci-" + unique
					digest := "sha256:" + sha256Hex([]byte(payload))
					base := "/v2/" + repo + "/demo/blobs/"
					path = base + digest
					do(t, &noRedirect, http.MethodPost, base+"uploads/?digest="+digest, cli.Token, payload, nil, http.StatusCreated)
				}
				if err != nil {
					t.Fatal(err)
				}
				removeBlob(payload)
				resp, _ := do(t, &noRedirect, http.MethodGet, path, "", "", nil, http.StatusUnauthorized)
				if resp.Header.Get("Location") != "" || resp.Header.Get("X-Arka-Offload") != "" {
					t.Fatal("private repository leaked a download location")
				}
				resp, _ = do(t, &noRedirect, http.MethodGet, path, member.Token, "", nil, http.StatusForbidden)
				if resp.Header.Get("Location") != "" || resp.Header.Get("X-Arka-Offload") != "" {
					t.Fatal("private repository leaked a download location to a member without grants")
				}

				resp, _ = do(t, &noRedirect, http.MethodGet, path, cli.Token, "", nil, http.StatusFound)
				signed, parseErr := url.Parse(resp.Header.Get("Location"))
				if parseErr != nil || resp.Header.Get("X-Arka-Offload") != "presign" ||
					signed.Host != s3URL.Host || signed.Scheme != s3URL.Scheme ||
					!strings.HasPrefix(signed.Path, "/"+bucket+"/") {
					t.Fatal("expected a RustFS presigned redirect")
				}
				q := signed.Query()
				if q.Get("X-Amz-Algorithm") != "AWS4-HMAC-SHA256" ||
					!strings.HasPrefix(q.Get("X-Amz-Credential"), accessKey+"/") ||
					q.Get("X-Amz-Expires") != "120" || len(q.Get("X-Amz-Signature")) != 64 {
					t.Fatal("invalid SigV4 presign metadata")
				}
				final, got := do(t, &follow, http.MethodGet, path, cli.Token, "", nil, http.StatusOK)
				if final.Request.URL.Host != s3URL.Host || final.Request.Header.Get("Authorization") != "" || got != payload {
					t.Fatal("redirect did not return verified bytes from RustFS without an Arka credential")
				}
			})
		}
		status, err := cli.GetObservabilityStatus(ctx)
		if err != nil || status.PresignRedirects != before.PresignRedirects+6 || status.PresignTTLSeconds != 120 {
			t.Fatalf("observability presign status = %+v (%v)", status, err)
		}
		_, body := do(t, &follow, http.MethodGet, "/api/v1/audits", cli.Token, "", nil, http.StatusOK)
		var audits api.AuditEventList
		if err := json.Unmarshal([]byte(body), &audits); err != nil {
			t.Fatal(err)
		}
		byFormat := make(map[string]int)
		for _, event := range audits.Items {
			if event.Action != "asset.download.presign" {
				continue
			}
			var detail struct{ Format string }
			if err := json.Unmarshal(event.Detail, &detail); err != nil {
				t.Fatal(err)
			}
			if event.Outcome != "success" || event.ResourceType != "asset" || event.ResourceID == "" || event.RequestID == "" {
				t.Fatalf("unexpected presign audit metadata: %+v", event)
			}
			byFormat[detail.Format]++
		}
		for _, name := range []string{"raw", "maven", "oci"} {
			if byFormat[name] != 2 {
				t.Errorf("%s presign audit count = %d, want 2", name, byFormat[name])
			}
		}
	})

	t.Run("rustfs_ranges_and_etag", func(t *testing.T) {
		head, _ := do(t, &noRedirect, http.MethodHead, rawPath, cli.Token, "", nil, http.StatusOK)
		etag := head.Header.Get("ETag")
		if etag == "" || head.Header.Get("Accept-Ranges") != "bytes" {
			t.Fatalf("missing validators: %v", head.Header)
		}
		size := len(rawPayload)
		for _, tc := range []struct {
			header     string
			start, end int
		}{{"bytes=0-15", 0, 16}, {"bytes=16-", 16, size}, {"bytes=-10", size - 10, size}} {
			resp, got := do(t, &noRedirect, http.MethodGet, rawPath, cli.Token, "", http.Header{"Range": {tc.header}}, http.StatusPartialContent)
			if want := fmt.Sprintf("bytes %d-%d/%d", tc.start, tc.end-1, size); resp.Header.Get("Content-Range") != want ||
				resp.ContentLength != int64(tc.end-tc.start) || got != rawPayload[tc.start:tc.end] || resp.Header.Get("Location") != "" {
				t.Errorf("range %s = %v %q, want %s", tc.header, resp.Header, got, want)
			}
		}
		resp, _ := do(t, &noRedirect, http.MethodGet, rawPath, cli.Token, "",
			http.Header{"Range": {fmt.Sprintf("bytes=%d-", size)}}, http.StatusRequestedRangeNotSatisfiable)
		if resp.Header.Get("Content-Range") != fmt.Sprintf("bytes */%d", size) || resp.Header.Get("Location") != "" {
			t.Errorf("unsatisfiable range headers: %v", resp.Header)
		}
		resp, body := do(t, &noRedirect, http.MethodGet, rawPath, cli.Token, "", http.Header{"If-None-Match": {etag}}, http.StatusNotModified)
		if body != "" || resp.Header.Get("ETag") != etag || resp.Header.Get("Location") != "" {
			t.Errorf("unexpected 304 response: %v %q", resp.Header, body)
		}
	})

	t.Run("maven_proxy_ttl_revalidation_and_negative_cache", func(t *testing.T) {
		const version = "/dev/arka/proxy/1.0.0/proxy-1.0.0.jar"
		const metadata = "/dev/arka/proxy/maven-metadata.xml"
		const missing = "/dev/arka/proxy/1.0.0/missing.jar"
		const validator = `"upstream-v1"`
		payloads := map[string]string{version: "jar-" + unique, metadata: "<metadata><!--" + unique + "--></metadata>"}
		for _, payload := range payloads {
			removeBlob(payload)
		}
		var mu sync.Mutex
		requests := make(map[string][]string)
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conditional := r.Header.Get("If-None-Match")
			mu.Lock()
			requests[r.URL.Path] = append(requests[r.URL.Path], conditional)
			mu.Unlock()
			if payload, ok := payloads[r.URL.Path]; ok {
				w.Header().Set("ETag", validator)
				if conditional == validator {
					w.WriteHeader(http.StatusNotModified)
					return
				}
				_, _ = io.WriteString(w, payload)
				return
			}
			http.NotFound(w, r)
		}))
		defer upstream.Close()
		assertRequests := func(path string, want ...string) {
			t.Helper()
			mu.Lock()
			defer mu.Unlock()
			got := requests[path]
			if len(got) != len(want) {
				t.Fatalf("upstream %s requests = %q, want %q", path, got, want)
			}
			for i := range want {
				if got[i] != want[i] {
					t.Fatalf("upstream %s validators = %q, want %q", path, got, want)
				}
			}
		}
		create(t, api.CreateRepositoryRequest{
			Name: "maven-proxy", Format: "maven", Type: "proxy", AnonymousRead: true,
			Upstream: &api.UpstreamConfigInput{URL: upstream.URL, PullThroughPersist: true,
				CacheTTLSeconds: 60, MetadataCacheTTLSec: 1, NegativeCacheTTLSec: 60},
		})
		get := func(path string, status int) {
			t.Helper()
			_, body := do(t, &follow, http.MethodGet, "/repository/maven-proxy"+path, "", "", nil, status)
			if status == http.StatusOK && body != payloads[path] {
				t.Fatalf("%s payload = %q, want %q", path, body, payloads[path])
			}
		}
		get(version, http.StatusOK)
		get(version, http.StatusOK)
		assertRequests(version, "")
		get(missing, http.StatusNotFound)
		get(missing, http.StatusNotFound)
		assertRequests(missing, "")
		get(metadata, http.StatusOK)
		assertRequests(metadata, "")
		time.Sleep(time.Second)
		get(metadata, http.StatusOK)
		get(metadata, http.StatusOK)
		assertRequests(metadata, "", validator)
		get(version, http.StatusOK)
		assertRequests(version, "")
	})

	t.Run("protected_prometheus_metrics", func(t *testing.T) {
		do(t, &follow, http.MethodGet, "/metrics", "", "", nil, http.StatusUnauthorized)
		do(t, &follow, http.MethodGet, "/metrics", "invalid-token", "", nil, http.StatusUnauthorized)
		for _, token := range []string{staticToken, cli.Token} {
			resp, metrics := do(t, &follow, http.MethodGet, "/metrics", token, "", nil, http.StatusOK)
			if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/plain; version=0.0.4") {
				t.Fatalf("unexpected Prometheus content type: %v", resp.Header)
			}
			for name, sample := range map[string]string{
				"arka_http_requests_total":        `{plane="protocol",format="raw",repo_type="hosted",method="GET",status_class="2xx"} 3`,
				"arka_proxy_cache_requests_total": `{format="maven",result="revalidated"} 1`,
				"arka_blobstore_operations_total": `{driver="s3",op="open_range",outcome="ok"} 3`,
				"arka_presign_redirects_total":    `{format="raw"} 2`,
				"arka_http_range_requests_total":  " 3",
				"arka_http_not_modified_total":    " 1",
				"arka_repository_bytes":           fmt.Sprintf(`{repository="raw-private",format="raw",type="hosted"} %d`, len(rawPayload)),
			} {
				kind := "counter"
				if name == "arka_repository_bytes" {
					kind = "gauge"
				}
				if !strings.Contains(metrics, "# TYPE "+name+" "+kind+"\n") || !strings.Contains(metrics, "\n"+name+sample+"\n") {
					t.Errorf("missing Prometheus %s sample %s%s", kind, name, sample)
				}
			}
			const totalBytes = "arka_storage_total_bytes"
			_, samples, hasSample := strings.Cut(metrics, "\n"+totalBytes+" ")
			value, _, _ := strings.Cut(samples, "\n")
			if n, err := strconv.Atoi(value); !hasSample || err != nil || n < len(rawPayload) ||
				!strings.Contains(metrics, "# TYPE "+totalBytes+" gauge\n") {
				t.Errorf("unexpected Prometheus storage gauge value %q", value)
			}
			for _, sample := range []string{
				`arka_proxy_cache_requests_total{format="maven",result="negative_hit"} 1`,
				`arka_proxy_cache_requests_total{format="maven",result="hit"} 3`,
			} {
				if !strings.Contains(metrics, "\n"+sample+"\n") {
					t.Errorf("missing Prometheus sample %s", sample)
				}
			}
		}
	})
}
