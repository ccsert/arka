package e2e

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/events"
	"github.com/ccsert/arka/internal/formats/apt"
	"github.com/ccsert/arka/internal/formats/cargo"
	"github.com/ccsert/arka/internal/formats/composer"
	"github.com/ccsert/arka/internal/formats/conan"
	"github.com/ccsert/arka/internal/formats/golang"
	"github.com/ccsert/arka/internal/formats/helm"
	"github.com/ccsert/arka/internal/formats/huggingface"
	"github.com/ccsert/arka/internal/formats/maven"
	"github.com/ccsert/arka/internal/formats/npm"
	"github.com/ccsert/arka/internal/formats/nuget"
	"github.com/ccsert/arka/internal/formats/oci"
	"github.com/ccsert/arka/internal/formats/pypi"
	"github.com/ccsert/arka/internal/formats/raw"
	"github.com/ccsert/arka/internal/formats/rpm"
	"github.com/ccsert/arka/internal/formats/rubygems"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/jobs"
	"github.com/ccsert/arka/internal/retention"
	"github.com/ccsert/arka/internal/spi"
	fsstore "github.com/ccsert/arka/internal/storage/fs"
	s3store "github.com/ccsert/arka/internal/storage/s3"
	"github.com/ccsert/arka/internal/store/postgres"
	"github.com/ccsert/arka/internal/webhooks"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

// TestLivePostgresWave3FormatsAndRustFS verifies all 6 Wave 3 format plugins
// (NuGet v3, APT, RPM, Composer, RubyGems, HuggingFace Hub) end-to-end against
// real PostgreSQL 16 and RustFS/S3 (with 302 presign offloading when configured).
func TestLivePostgresWave3FormatsAndRustFS(t *testing.T) {
	dsn := os.Getenv("ARKA_E2E_DATABASE_URL")
	if dsn == "" {
		t.Skip("set ARKA_E2E_DATABASE_URL to run live PostgreSQL Wave 3 E2E tests")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	pgStore, err := postgres.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	defer pgStore.Close()

	if err := pgStore.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if _, err := pgStore.Pool().Exec(ctx, `
		TRUNCATE async_jobs, scheduler_leases, storage_pools, users, audit_events, webhooks, migration_sources CASCADE
	`); err != nil {
		t.Fatalf("truncate: %v", err)
	}

	blobReg := spi.NewBlobStoreRegistry()
	blobReg.MustRegister("fs", fsstore.Factory)
	blobReg.MustRegister("s3", s3store.Factory)

	s3Endpoint := strings.TrimSpace(os.Getenv("ARKA_TEST_S3_ENDPOINT"))
	useS3 := s3Endpoint != ""
	var defaultPool domain.StoragePool
	var defaultBS spi.BlobStore
	if useS3 {
		access := os.Getenv("ARKA_TEST_S3_ACCESS_KEY")
		if access == "" {
			access = "arka-rustfs"
		}
		secret := os.Getenv("ARKA_TEST_S3_SECRET_KEY")
		if secret == "" {
			secret = "arka-rustfs-dev-password"
		}
		autoCreate := true
		cfgBytes, _ := json.Marshal(s3store.Config{
			Endpoint:         s3Endpoint,
			Region:           "us-east-1",
			Bucket:           "arka-e2e-wave3",
			AccessKey:        access,
			SecretKey:        secret,
			PathStyle:        true,
			AutoCreateBucket: &autoCreate,
		})
		defaultPool, err = pgStore.EnsureDefaultPool(ctx, domain.StoragePool{
			Name: "wave3-rustfs", Driver: "s3", Config: cfgBytes, IsDefault: true,
		})
		if err != nil {
			t.Fatalf("ensure s3 pool: %v", err)
		}
		defaultBS, err = blobReg.Build(ctx, "s3", defaultPool.Config)
		if err != nil {
			t.Fatalf("build s3 blobstore: %v", err)
		}
	} else {
		cfgBytes, _ := json.Marshal(fsstore.Config{RootDir: t.TempDir()})
		defaultPool, err = pgStore.EnsureDefaultPool(ctx, domain.StoragePool{
			Name: "wave3-fs", Driver: "fs", Config: cfgBytes, IsDefault: true,
		})
		if err != nil {
			t.Fatalf("ensure fs pool: %v", err)
		}
		defaultBS, err = blobReg.Build(ctx, "fs", defaultPool.Config)
		if err != nil {
			t.Fatalf("build fs blobstore: %v", err)
		}
	}

	fmtReg := spi.NewFormatRegistry()
	for _, d := range []spi.FormatDriver{
		raw.New(), maven.New(), npm.New(), pypi.New(), oci.New(),
		golang.New(), cargo.New(), helm.New(), conan.New(),
		nuget.New(), apt.New(), rpm.New(), composer.New(), rubygems.New(), huggingface.New(),
	} {
		fmtReg.MustRegister(d)
	}

	bus := events.NewBus()
	authSvc := auth.NewService(pgStore, "wave3-e2e-key", time.Hour)
	var baseURL string
	kernel := core.NewKernel(core.KernelOptions{
		Store:            pgStore,
		Formats:          fmtReg,
		BlobStores:       blobReg,
		Auth:             authSvc,
		Events:           bus,
		BaseURL:          "http://127.0.0.1",
		DefaultPoolID:    defaultPool.ID,
		DefaultBlobStore: defaultBS,
		JobEnqueuer:      pgStore,
		Presign: core.PresignConfig{
			Enabled:  useS3,
			TTL:      2 * time.Minute,
			MinBytes: 1,
		},
	})
	defer func() { _ = kernel.Shutdown(context.Background()) }()

	if err := kernel.BootstrapAdmin(ctx, "admin", "wave3-admin-pass"); err != nil {
		t.Fatalf("bootstrap admin: %v", err)
	}
	retSvc := retention.NewService(pgStore, pgStore, pgStore, kernel.ResolveBlobStore, bus)
	retSvc.SetLocker(pgStore)
	wh := webhooks.NewDispatcher(pgStore, false)
	wh.SetEnqueuer(pgStore)
	defer func() { _ = wh.Shutdown(context.Background()) }()

	worker := jobs.NewWorker(jobs.Options{
		Store:        pgStore,
		Maintenance:  retSvc,
		Repositories: kernel,
		Webhooks:     wh,
		ReplicaID:    "wave3-e2e",
		Concurrency:  2,
		PollInterval: 20 * time.Millisecond,
		LeaseTTL:     5 * time.Second,
	})
	worker.Start()
	defer func() {
		sdCtx, sdCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer sdCancel()
		_ = worker.Shutdown(sdCtx)
	}()

	srv := httptest.NewServer(httpapi.NewServer(httpapi.ServerOptions{
		Kernel:     kernel,
		Enterprise: pgStore,
		Operations: pgStore,
		Webhooks:   wh,
		Retention:  retSvc,
		ReplicaID:  "wave3-e2e",
	}).Handler())
	defer srv.Close()
	baseURL = srv.URL

	cli := client.New(baseURL, "")
	login, err := cli.Login(ctx, api.LoginRequest{Username: "admin", Password: "wave3-admin-pass"})
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	cli.Token = login.Token

	// Create API token via POST /api/v1/tokens for native protocol auth (X-NuGet-ApiKey & RubyGems raw token).
	tokBody, _ := json.Marshal(api.CreateAPITokenRequest{Name: "wave3-ci"})
	tokReq, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/tokens", bytes.NewReader(tokBody))
	if err != nil {
		t.Fatalf("build token req: %v", err)
	}
	tokReq.Header.Set("Authorization", "Bearer "+cli.Token)
	tokReq.Header.Set("Content-Type", "application/json")
	tokHTTPResp, err := cli.HTTPClient.Do(tokReq)
	if err != nil {
		t.Fatalf("create api token: %v", err)
	}
	var tokResp api.CreateAPITokenResponse
	if err := json.NewDecoder(tokHTTPResp.Body).Decode(&tokResp); err != nil {
		_ = tokHTTPResp.Body.Close()
		t.Fatalf("decode token resp: %v", err)
	}
	_ = tokHTTPResp.Body.Close()
	if tokHTTPResp.StatusCode != http.StatusCreated || tokResp.Plaintext == "" {
		t.Fatalf("create token status=%d", tokHTTPResp.StatusCode)
	}
	apiToken := tokResp.Plaintext

	noRedirectHTTP := &http.Client{
		Timeout: 15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	doReq := func(t *testing.T, hc *http.Client, method, path string, body []byte, hdr http.Header) (*http.Response, []byte) {
		t.Helper()
		if hc == nil {
			hc = cli.HTTPClient
		}
		var r io.Reader
		if body != nil {
			r = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, baseURL+path, r)
		if err != nil {
			t.Fatal(err)
		}
		for k, vals := range hdr {
			for _, v := range vals {
				req.Header.Add(k, v)
			}
		}
		resp, err := hc.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		out, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp, out
	}

	assertDownload := func(t *testing.T, path string, expected []byte, hdr http.Header) {
		t.Helper()
		if useS3 {
			resp, _ := doReq(t, noRedirectHTTP, http.MethodGet, path, nil, hdr)
			if resp.StatusCode != http.StatusFound {
				t.Fatalf("GET %s expected 302 presign redirect with RustFS, got %d", path, resp.StatusCode)
			}
			loc := resp.Header.Get("Location")
			if !strings.Contains(loc, "X-Amz-Signature=") {
				t.Fatalf("GET %s expected SigV4 presign Location, got %q", path, loc)
			}
		}
		resp, got := doReq(t, cli.HTTPClient, http.MethodGet, path, nil, hdr)
		if resp.StatusCode != http.StatusOK || !bytes.Equal(got, expected) {
			t.Fatalf("GET %s status=%d bytes=%d want=%d", path, resp.StatusCode, len(got), len(expected))
		}
	}

	awaitReindex := func(t *testing.T, repoID string) {
		t.Helper()
		job, err := cli.EnqueueJob(ctx, api.EnqueueJobRequest{Kind: "metadata_reindex", RepoID: repoID})
		if err != nil {
			t.Fatalf("enqueue reindex: %v", err)
		}
		deadline := time.Now().Add(10 * time.Second)
		for {
			cur, err := cli.GetJob(ctx, job.ID)
			if err != nil {
				t.Fatal(err)
			}
			if cur.Status == "succeeded" {
				return
			}
			if cur.Status == "failed" || cur.Status == "dead_letter" {
				t.Fatalf("reindex job failed: %+v", cur)
			}
			if time.Now().After(deadline) {
				t.Fatalf("reindex job timeout: %+v", cur)
			}
			time.Sleep(25 * time.Millisecond)
		}
	}

	// Verify all 15 format drivers are registered dynamically.
	fmts, err := cli.ListFormats(ctx)
	if err != nil {
		t.Fatalf("list formats: %v", err)
	}
	if fmts.Total != 15 {
		t.Fatalf("expected 15 registered formats, got %d", fmts.Total)
	}

	bearer := http.Header{"Authorization": {"Bearer " + cli.Token}}

	// 1. NuGet v3 (including native X-NuGet-ApiKey push + service index + search + RustFS 302 + reindex)
	t.Run("nuget_v3", func(t *testing.T) {
		repo, err := cli.CreateRepository(ctx, api.CreateRepositoryRequest{
			Name: "nuget-hosted", Format: "nuget", Type: "hosted", AnonymousRead: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		pkg := buildNupkgFixture(t, "Arka.Sdk", "2.1.0")
		resp, _ := doReq(t, nil, http.MethodPut, "/repository/nuget-hosted/api/v2/package", pkg, http.Header{
			"X-NuGet-ApiKey": {apiToken},
		})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("nuget push status=%d", resp.StatusCode)
		}
		resp, body := doReq(t, nil, http.MethodGet, "/repository/nuget-hosted/v3/index.json", nil, nil)
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "PackageBaseAddress/3.0.0") {
			t.Fatalf("nuget index.json status=%d body=%s", resp.StatusCode, body)
		}
		resp, body = doReq(t, nil, http.MethodGet, "/repository/nuget-hosted/v3-flatcontainer/arka.sdk/index.json", nil, nil)
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"2.1.0"`) {
			t.Fatalf("nuget versions status=%d body=%s", resp.StatusCode, body)
		}
		assertDownload(t, "/repository/nuget-hosted/v3-flatcontainer/arka.sdk/2.1.0/arka.sdk.2.1.0.nupkg", pkg, nil)
		resp, body = doReq(t, nil, http.MethodGet, "/repository/nuget-hosted/v3/search?q=arka", nil, nil)
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"Arka.Sdk"`) {
			t.Fatalf("nuget search status=%d body=%s", resp.StatusCode, body)
		}
		awaitReindex(t, repo.ID)
	})

	// 2. APT (Debian)
	t.Run("apt_debian", func(t *testing.T) {
		repo, err := cli.CreateRepository(ctx, api.CreateRepositoryRequest{
			Name: "apt-hosted", Format: "apt", Type: "hosted", AnonymousRead: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		deb := buildDebFixture(t, "arka-cli", "1.4.0-1", "amd64")
		resp, _ := doReq(t, nil, http.MethodPut, "/repository/apt-hosted/arka-cli_1.4.0-1_amd64.deb", deb, bearer)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("apt upload status=%d", resp.StatusCode)
		}
		resp, body := doReq(t, nil, http.MethodGet, "/repository/apt-hosted/dists/stable/Release", nil, nil)
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "main/binary-amd64/Packages.gz") {
			t.Fatalf("apt Release status=%d body=%s", resp.StatusCode, body)
		}
		resp, _ = doReq(t, nil, http.MethodGet, "/repository/apt-hosted/dists/stable/InRelease", nil, nil)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("unsigned apt InRelease must 404 for apt-get Release fallback, got %d", resp.StatusCode)
		}
		resp, body = doReq(t, nil, http.MethodGet, "/repository/apt-hosted/dists/stable/main/binary-amd64/Packages", nil, nil)
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "Package: arka-cli") {
			t.Fatalf("apt Packages status=%d body=%s", resp.StatusCode, body)
		}
		assertDownload(t, "/repository/apt-hosted/pool/main/a/arka-cli/arka-cli_1.4.0-1_amd64.deb", deb, nil)
		awaitReindex(t, repo.ID)
	})

	// 3. RPM (YUM/DNF)
	t.Run("rpm_yum_dnf", func(t *testing.T) {
		repo, err := cli.CreateRepository(ctx, api.CreateRepositoryRequest{
			Name: "rpm-hosted", Format: "rpm", Type: "hosted", AnonymousRead: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		rpmBytes := buildRPMFixture("arka-agent", "1.0.0", "1.el9", "x86_64")
		resp, _ := doReq(t, nil, http.MethodPut, "/repository/rpm-hosted/arka-agent-1.0.0-1.el9.x86_64.rpm", rpmBytes, bearer)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("rpm upload status=%d", resp.StatusCode)
		}
		resp, body := doReq(t, nil, http.MethodGet, "/repository/rpm-hosted/repodata/repomd.xml", nil, nil)
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `type="primary"`) {
			t.Fatalf("repomd.xml status=%d body=%s", resp.StatusCode, body)
		}
		resp, gz := doReq(t, nil, http.MethodGet, "/repository/rpm-hosted/repodata/primary.xml.gz", nil, nil)
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(gunzipFixture(t, gz)), "<name>arka-agent</name>") {
			t.Fatalf("primary.xml.gz status=%d", resp.StatusCode)
		}
		assertDownload(t, "/repository/rpm-hosted/packages/x86_64/arka-agent-1.0.0-1.el9.x86_64.rpm", rpmBytes, nil)
		awaitReindex(t, repo.ID)
	})

	// 4. Composer (PHP)
	t.Run("composer_php", func(t *testing.T) {
		repo, err := cli.CreateRepository(ctx, api.CreateRepositoryRequest{
			Name: "composer-hosted", Format: "composer", Type: "hosted", AnonymousRead: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		pkgZip := buildZipFixture(t, "composer.json", `{"name":"acme/http-kit","version":"1.2.3","type":"library","require":{"php":">=8.2"}}`)
		resp, _ := doReq(t, nil, http.MethodPut, "/repository/composer-hosted/dists/acme/http-kit/1.2.3.zip", pkgZip, bearer)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("composer upload status=%d", resp.StatusCode)
		}
		resp, body := doReq(t, nil, http.MethodGet, "/repository/composer-hosted/packages.json", nil, nil)
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "/p2/%package%.json") {
			t.Fatalf("packages.json status=%d body=%s", resp.StatusCode, body)
		}
		resp, body = doReq(t, nil, http.MethodGet, "/repository/composer-hosted/p2/acme/http-kit.json", nil, nil)
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"1.2.3"`) {
			t.Fatalf("p2 metadata status=%d body=%s", resp.StatusCode, body)
		}
		assertDownload(t, "/repository/composer-hosted/dists/acme/http-kit/1.2.3.zip", pkgZip, nil)
		awaitReindex(t, repo.ID)
	})

	// 5. RubyGems (raw Authorization: arkat_... token push + Compact Index + Marshal 4.8 + RustFS 302 + reindex)
	t.Run("rubygems", func(t *testing.T) {
		repo, err := cli.CreateRepository(ctx, api.CreateRepositoryRequest{
			Name: "gems-hosted", Format: "rubygems", Type: "hosted", AnonymousRead: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		gemBytes := buildGemFixture(t, "arka-kit", "0.9.1")
		resp, _ := doReq(t, nil, http.MethodPost, "/repository/gems-hosted/api/v1/gems", gemBytes, http.Header{
			"Authorization": {apiToken},
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("gem push status=%d", resp.StatusCode)
		}
		resp, body := doReq(t, nil, http.MethodGet, "/repository/gems-hosted/versions", nil, nil)
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "arka-kit 0.9.1") {
			t.Fatalf("rubygems versions status=%d body=%s", resp.StatusCode, body)
		}
		resp, gz := doReq(t, nil, http.MethodGet, "/repository/gems-hosted/specs.4.8.gz", nil, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("specs.4.8.gz status=%d", resp.StatusCode)
		}
		marshalRaw := gunzipFixture(t, gz)
		if len(marshalRaw) < 2 || marshalRaw[0] != 0x04 || marshalRaw[1] != 0x08 {
			t.Fatalf("invalid Ruby Marshal 4.8 header: %x", marshalRaw[:min(4, len(marshalRaw))])
		}
		resp, quickRaw := doReq(t, nil, http.MethodGet, "/repository/gems-hosted/quick/Marshal.4.8/arka-kit-0.9.1.gemspec.rz", nil, nil)
		if resp.StatusCode != http.StatusOK || len(quickRaw) < 4 {
			t.Fatalf("quick gemspec.rz status=%d len=%d", resp.StatusCode, len(quickRaw))
		}
		assertDownload(t, "/repository/gems-hosted/gems/arka-kit-0.9.1.gem", gemBytes, nil)
		awaitReindex(t, repo.ID)
	})

	// 6. HuggingFace Hub (AI Models: streaming safetensors upload, ModelInfo, tree, whoami-v2, Range 206, RustFS 302)
	t.Run("huggingface_hub", func(t *testing.T) {
		_, err := cli.CreateRepository(ctx, api.CreateRepositoryRequest{
			Name: "hf-models", Format: "huggingface", Type: "hosted", AnonymousRead: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		cfgJSON := []byte(`{"architectures":["LlamaForCausalLM"],"vocab_size":32000}`)
		weights := bytes.Repeat([]byte("SAFETENSORS-WEIGHT-BLOCK-"), 256)

		resp, _ := doReq(t, nil, http.MethodPut, "/repository/hf-models/acme/demo-llm/resolve/main/config.json", cfgJSON, bearer)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("hf config upload status=%d", resp.StatusCode)
		}
		resp, _ = doReq(t, nil, http.MethodPut, "/repository/hf-models/acme/demo-llm/resolve/main/model.safetensors", weights, bearer)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("hf weights upload status=%d", resp.StatusCode)
		}

		resp, body := doReq(t, nil, http.MethodGet, "/repository/hf-models/api/whoami-v2", nil, bearer)
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"admin"`) {
			t.Fatalf("hf whoami status=%d body=%s", resp.StatusCode, body)
		}
		resp, body = doReq(t, nil, http.MethodGet, "/repository/hf-models/api/models/acme/demo-llm", nil, nil)
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "model.safetensors") {
			t.Fatalf("hf model info status=%d body=%s", resp.StatusCode, body)
		}
		resp, body = doReq(t, nil, http.MethodGet, "/repository/hf-models/api/models/acme/demo-llm/tree/main", nil, nil)
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "config.json") {
			t.Fatalf("hf tree status=%d body=%s", resp.StatusCode, body)
		}

		assertDownload(t, "/repository/hf-models/acme/demo-llm/resolve/main/model.safetensors", weights, nil)

		// Verify HTTP Range 206 resume on model weights (always served directly with 206 even when presign is enabled).
		resp, partial := doReq(t, noRedirectHTTP, http.MethodGet, "/repository/hf-models/acme/demo-llm/resolve/main/model.safetensors", nil, http.Header{
			"Range": {"bytes=0-31"},
		})
		if resp.StatusCode != http.StatusPartialContent || !bytes.Equal(partial, weights[:32]) {
			t.Fatalf("hf range 206 status=%d len=%d", resp.StatusCode, len(partial))
		}
		if resp.Header.Get("X-Repo-Commit") != "main" || resp.Header.Get("X-Linked-Etag") == "" {
			t.Fatalf("missing HF headers: commit=%q etag=%q", resp.Header.Get("X-Repo-Commit"), resp.Header.Get("X-Linked-Etag"))
		}
	})

	// 7. Pagination >200 regression test (verifies WalkRepositoryAssets across Postgres 200-row page boundary)
	t.Run("pagination_over_200", func(t *testing.T) {
		const count = 205

		// Composer: 205 versions of acme/bulk
		compRepo, err := cli.CreateRepository(ctx, api.CreateRepositoryRequest{
			Name: "composer-bulk", Format: "composer", Type: "hosted", AnonymousRead: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		compDomain, err := pgStore.GetRepositoryByName(ctx, "composer-bulk")
		if err != nil {
			t.Fatal(err)
		}
		bulkZip := buildZipFixture(t, "composer.json", `{"name":"acme/bulk","version":"1.0.0","type":"library"}`)
		for i := 1; i <= count; i++ {
			ver := fmt.Sprintf("1.0.%d", i)
			if _, err := kernel.PutAsset(ctx, spi.PutAssetRequest{
				Repository:  compDomain,
				RelPath:     fmt.Sprintf("dists/acme/bulk/%s.zip", ver),
				ContentType: "application/zip",
				Body:        bytes.NewReader(bulkZip),
				Coordinate:  &spi.Coordinate{Namespace: "acme", Name: "bulk", Version: ver},
			}); err != nil {
				t.Fatalf("seed composer %d: %v", i, err)
			}
		}
		resp, body := doReq(t, nil, http.MethodGet, "/repository/composer-bulk/p2/acme/bulk.json", nil, nil)
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"1.0.205"`) {
			t.Fatalf("composer >200 missing version 1.0.205: status=%d", resp.StatusCode)
		}
		awaitReindex(t, compRepo.ID)

		// RubyGems: 205 gems
		gemRepo, err := cli.CreateRepository(ctx, api.CreateRepositoryRequest{
			Name: "gems-bulk", Format: "rubygems", Type: "hosted", AnonymousRead: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		gemDomain, err := pgStore.GetRepositoryByName(ctx, "gems-bulk")
		if err != nil {
			t.Fatal(err)
		}
		for i := 1; i <= count; i++ {
			name := fmt.Sprintf("bulk-%03d", i)
			raw := buildGemFixture(t, name, "1.0.0")
			if _, err := kernel.PutAsset(ctx, spi.PutAssetRequest{
				Repository:  gemDomain,
				RelPath:     fmt.Sprintf("gems/%s-1.0.0.gem", name),
				ContentType: "application/octet-stream",
				Body:        bytes.NewReader(raw),
				Coordinate:  &spi.Coordinate{Name: name, Version: "1.0.0"},
			}); err != nil {
				t.Fatalf("seed gem %d: %v", i, err)
			}
		}
		resp, body = doReq(t, nil, http.MethodGet, "/repository/gems-bulk/versions", nil, nil)
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "bulk-205 1.0.0") {
			t.Fatalf("rubygems >200 missing bulk-205: status=%d", resp.StatusCode)
		}
		resp, _ = doReq(t, nil, http.MethodGet, "/repository/gems-bulk/quick/Marshal.4.8/bulk-205-1.0.0.gemspec.rz", nil, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("rubygems >200 quick gemspec for bulk-205 status=%d", resp.StatusCode)
		}
		awaitReindex(t, gemRepo.ID)

		// HuggingFace: 205 models
		if _, err := cli.CreateRepository(ctx, api.CreateRepositoryRequest{
			Name: "hf-bulk", Format: "huggingface", Type: "hosted", AnonymousRead: true,
		}); err != nil {
			t.Fatal(err)
		}
		hfDomain, err := pgStore.GetRepositoryByName(ctx, "hf-bulk")
		if err != nil {
			t.Fatal(err)
		}
		cfg := []byte(`{"model_type":"llama"}`)
		for i := 1; i <= count; i++ {
			modelID := fmt.Sprintf("acme/model-%03d", i)
			if _, err := kernel.PutAsset(ctx, spi.PutAssetRequest{
				Repository:  hfDomain,
				RelPath:     fmt.Sprintf("models/%s/resolve/main/config.json", modelID),
				ContentType: "application/json",
				Body:        bytes.NewReader(cfg),
				Coordinate:  &spi.Coordinate{Namespace: "acme", Name: fmt.Sprintf("model-%03d", i), Version: "main"},
			}); err != nil {
				t.Fatalf("seed hf %d: %v", i, err)
			}
		}
		resp, body = doReq(t, nil, http.MethodGet, "/repository/hf-bulk/api/models", nil, nil)
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"acme/model-205"`) {
			t.Fatalf("huggingface >200 missing acme/model-205: status=%d", resp.StatusCode)
		}
	})
}

func buildNupkgFixture(t *testing.T, id, version string) []byte {
	t.Helper()
	nuspec := fmt.Sprintf(`<?xml version="1.0"?><package xmlns="http://schemas.microsoft.com/packaging/2013/05/nuspec.xsd"><metadata><id>%s</id><version>%s</version><authors>Arka</authors><description>E2E NuGet fixture</description></metadata></package>`, id, version)
	return buildZipFixture(t, id+".nuspec", nuspec)
}

func buildZipFixture(t *testing.T, filename, content string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	f, err := zw.Create(filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(f, content); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func buildDebFixture(t *testing.T, pkg, version, arch string) []byte {
	t.Helper()
	tarGz := func(name, content string) []byte {
		var b bytes.Buffer
		gz := gzip.NewWriter(&b)
		tw := tar.NewWriter(gz)
		_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0644, Size: int64(len(content)), Typeflag: tar.TypeReg})
		_, _ = io.WriteString(tw, content)
		_ = tw.Close()
		_ = gz.Close()
		return b.Bytes()
	}
	control := fmt.Sprintf("Package: %s\nVersion: %s\nArchitecture: %s\nMaintainer: Arka <ops@arka.dev>\nDescription: E2E Debian package\n", pkg, version, arch)
	var out bytes.Buffer
	out.WriteString("!<arch>\n")
	for _, m := range []struct {
		name string
		data []byte
	}{
		{"debian-binary", []byte("2.0\n")},
		{"control.tar.gz", tarGz("./control", control)},
		{"data.tar.gz", tarGz("./usr/bin/arka-cli", "binary")},
	} {
		fmt.Fprintf(&out, "%-16s%-12d%-6d%-6d%-8o%-10d`\n", m.name+"/", 0, 0, 0, 0644, len(m.data))
		out.Write(m.data)
		if len(m.data)%2 != 0 {
			out.WriteByte('\n')
		}
	}
	return out.Bytes()
}

func buildRPMFixture(name, version, release, arch string) []byte {
	type rpmTag struct {
		id, kind, count uint32
		data            []byte
	}
	buildHdr := func(tags ...rpmTag) []byte {
		var idx, data []byte
		for _, tg := range tags {
			if tg.kind == 4 {
				for len(data)%4 != 0 {
					data = append(data, 0)
				}
			}
			for _, v := range []uint32{tg.id, tg.kind, uint32(len(data)), tg.count} {
				idx = binary.BigEndian.AppendUint32(idx, v)
			}
			data = append(data, tg.data...)
		}
		out := []byte{0x8e, 0xad, 0xe8, 0x01, 0, 0, 0, 0}
		out = binary.BigEndian.AppendUint32(out, uint32(len(tags)))
		out = binary.BigEndian.AppendUint32(out, uint32(len(data)))
		out = append(out, idx...)
		return append(out, data...)
	}
	txt := func(id uint32, s string) rpmTag { return rpmTag{id, 6, 1, append([]byte(s), 0)} }
	u32 := func(id, v uint32) rpmTag { return rpmTag{id, 4, 1, binary.BigEndian.AppendUint32(nil, v)} }

	lead := make([]byte, 96)
	copy(lead, []byte{0xed, 0xab, 0xee, 0xdb, 3})
	sig := buildHdr(rpmTag{1004, 7, 3, []byte{1, 2, 3}})
	for len(sig)%8 != 0 {
		sig = append(sig, 0)
	}
	main := buildHdr(
		txt(1000, name),
		txt(1001, version),
		txt(1002, release),
		txt(1004, "Arka RPM E2E package"),
		txt(1005, "RPM E2E fixture"),
		u32(1009, 512),
		txt(1014, "Apache-2.0"),
		txt(1016, "Applications/System"),
		txt(1022, arch),
	)
	return append(append(append(lead, sig...), main...), []byte("rpm-payload")...)
}

func buildGemFixture(t *testing.T, name, version string) []byte {
	t.Helper()
	gzBytes := func(raw []byte) []byte {
		var b bytes.Buffer
		w := gzip.NewWriter(&b)
		_, _ = w.Write(raw)
		_ = w.Close()
		return b.Bytes()
	}
	meta := fmt.Sprintf("--- !ruby/object:Gem::Specification\nname: %s\nversion: !ruby/object:Gem::Version\n  version: '%s'\nplatform: ruby\nsummary: E2E RubyGem\nauthors:\n- Arka\n", name, version)
	var dataTar bytes.Buffer
	dw := tar.NewWriter(&dataTar)
	code := []byte("module ArkaKit; end\n")
	_ = dw.WriteHeader(&tar.Header{Name: "lib/arka_kit.rb", Mode: 0644, Size: int64(len(code))})
	_, _ = dw.Write(code)
	_ = dw.Close()

	var out bytes.Buffer
	tw := tar.NewWriter(&out)
	for _, entry := range []struct {
		name string
		data []byte
	}{
		{"metadata.gz", gzBytes([]byte(meta))},
		{"data.tar.gz", gzBytes(dataTar.Bytes())},
	} {
		_ = tw.WriteHeader(&tar.Header{Name: entry.name, Mode: 0644, Size: int64(len(entry.data))})
		_, _ = tw.Write(entry.data)
	}
	_ = tw.Close()
	return out.Bytes()
}

func gunzipFixture(t *testing.T, raw []byte) []byte {
	t.Helper()
	r, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return out
}
