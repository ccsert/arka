package e2e

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/events"
	"github.com/ccsert/arka/internal/formats/maven"
	"github.com/ccsert/arka/internal/formats/npm"
	"github.com/ccsert/arka/internal/formats/oci"
	"github.com/ccsert/arka/internal/formats/pypi"
	"github.com/ccsert/arka/internal/formats/raw"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/migration/nexus3"
	"github.com/ccsert/arka/internal/retention"
	"github.com/ccsert/arka/internal/spi"
	fsstore "github.com/ccsert/arka/internal/storage/fs"
	"github.com/ccsert/arka/internal/store/postgres"
	"github.com/ccsert/arka/internal/webhooks"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestLivePostgresEnterpriseAndPluginsE2E(t *testing.T) {
	dbURL := strings.TrimSpace(os.Getenv("ARKA_E2E_DATABASE_URL"))
	if dbURL == "" {
		t.Skip("set ARKA_E2E_DATABASE_URL to run live PostgreSQL E2E suite")
	}

	ctx := context.Background()
	pgStore, err := postgres.Open(ctx, dbURL)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	defer pgStore.Close()

	if err := pgStore.Migrate(ctx); err != nil {
		t.Fatalf("migrate postgres: %v", err)
	}

	_, err = pgStore.Pool().Exec(ctx, `
		TRUNCATE TABLE webhook_deliveries, webhooks, retention_policies, oidc_providers,
		               audit_events, migration_jobs, migration_sources, assets, artifacts, blobs,
		               repository_grants, group_members, repositories, api_tokens, users, storage_pools CASCADE
	`)
	if err != nil {
		t.Fatalf("truncate tables: %v", err)
	}

	blobDir := t.TempDir()
	fsCfg, _ := json.Marshal(fsstore.Config{RootDir: blobDir})
	pool, err := pgStore.EnsureDefaultPool(ctx, domain.StoragePool{
		Name: "default", Driver: "fs", Config: fsCfg, IsDefault: true,
	})
	if err != nil {
		t.Fatalf("ensure default pool: %v", err)
	}

	blobReg := spi.NewBlobStoreRegistry()
	blobReg.MustRegister("fs", fsstore.Factory)
	bs, err := blobReg.Build(ctx, pool.Driver, pool.Config)
	if err != nil {
		t.Fatalf("build blob store: %v", err)
	}

	fmtReg := spi.NewFormatRegistry()
	fmtReg.MustRegister(raw.New())
	fmtReg.MustRegister(maven.New())
	fmtReg.MustRegister(npm.New())
	fmtReg.MustRegister(pypi.New())
	fmtReg.MustRegister(oci.New())

	migReg := spi.NewMigrationSourceRegistry()
	migReg.MustRegister(nexus3.New())

	authSvc := auth.NewService(pgStore, "e2e-enterprise-key", time.Hour)
	oidcSvc := auth.NewOIDCService(authSvc, pgStore, pgStore, nil)
	bus := events.NewBus()

	whDispatcher := webhooks.NewDispatcher(pgStore, true)
	whDispatcher.Attach(bus)

	var srv *httptest.Server
	kernel := core.NewKernel(core.KernelOptions{
		Store:            pgStore,
		Formats:          fmtReg,
		BlobStores:       blobReg,
		MigrationDrivers: migReg,
		Auth:             authSvc,
		Events:           bus,
		BaseURL:          "http://arka.local",
		DefaultPoolID:    pool.ID,
		DefaultBlobStore: bs,
	})
	retSvc := retention.NewService(pgStore, pgStore, pgStore, kernel.ResolveBlobStore, bus)
	retSvc.SetSemanticRuntime(kernel)
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = kernel.Shutdown(shutCtx)
		_ = whDispatcher.Shutdown(shutCtx)
	}()

	if err := kernel.BootstrapAdmin(ctx, "admin", "super-secret-pass"); err != nil {
		t.Fatalf("bootstrap admin: %v", err)
	}

	apiSrv := httpapi.NewServer(httpapi.ServerOptions{
		Kernel:     kernel,
		Enterprise: pgStore,
		Webhooks:   whDispatcher,
		Retention:  retSvc,
		OIDC:       oidcSvc,
	})
	srv = httptest.NewServer(apiSrv.Handler())
	defer srv.Close()

	cli := client.New(srv.URL, "")
	loginRes, err := cli.Login(ctx, api.LoginRequest{Username: "admin", Password: "super-secret-pass"})
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	cli.Token = loginRes.Token

	// 1. Verify all 5 format plugins are dynamically registered (0 core switches, 0 DDL changes).
	fmts, err := cli.ListFormats(ctx)
	if err != nil || len(fmts.Items) != 5 {
		t.Fatalf("expected 5 registered formats, got %+v (%v)", fmts, err)
	}

	// 2. Register a real HMAC-signed Webhook receiver and verify delivery on repo creation.
	var webhookHits atomic.Int32
	var validSig atomic.Bool
	whSecret := "top-secret-hmac"
	whSink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		sig := r.Header.Get(webhooks.HeaderSignature)
		if webhooks.VerifySignature(whSecret, body, sig) {
			validSig.Store(true)
		}
		webhookHits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer whSink.Close()

	wh, err := cli.CreateWebhook(ctx, api.CreateWebhookRequest{
		Name: "e2e-sink", URL: whSink.URL, Secret: whSecret, Events: []string{"*"},
	})
	if err != nil {
		t.Fatalf("create webhook: %v", err)
	}

	// 3. Test npm Hosted publish & packument/tarball read
	_, err = cli.CreateRepository(ctx, api.CreateRepositoryRequest{
		Name: "npm-hosted", Format: "npm", Type: "hosted", AnonymousRead: true,
	})
	if err != nil {
		t.Fatalf("create npm-hosted: %v", err)
	}
	tgzBytes := []byte("fake-npm-tgz-bytes")
	publishBody, _ := json.Marshal(map[string]any{
		"name": "@acme/hello",
		"dist-tags": map[string]string{
			"latest": "1.0.0",
		},
		"versions": map[string]any{
			"1.0.0": map[string]any{
				"name":    "@acme/hello",
				"version": "1.0.0",
				"dist":    map[string]any{"tarball": "http://placeholder/hello-1.0.0.tgz"},
			},
		},
		"_attachments": map[string]any{
			"@acme/hello-1.0.0.tgz": map[string]any{
				"content_type": "application/octet-stream",
				"data":         base64.StdEncoding.EncodeToString(tgzBytes),
			},
		},
	})
	npmReq, _ := http.NewRequestWithContext(ctx, http.MethodPut, srv.URL+"/repository/npm-hosted/@acme%2fhello", bytes.NewReader(publishBody))
	npmReq.Header.Set("Authorization", "Bearer "+cli.Token)
	npmReq.Header.Set("Content-Type", "application/json")
	npmResp, err := http.DefaultClient.Do(npmReq)
	if err != nil || (npmResp.StatusCode != http.StatusOK && npmResp.StatusCode != http.StatusCreated) {
		t.Fatalf("npm publish failed: err=%v resp=%v", err, npmResp)
	}
	_ = npmResp.Body.Close()

	packResp, err := http.Get(srv.URL + "/repository/npm-hosted/@acme%2fhello")
	if err != nil || packResp.StatusCode != http.StatusOK {
		t.Fatalf("npm GET packument failed: err=%v resp=%v", err, packResp)
	}
	packBytes, _ := io.ReadAll(packResp.Body)
	_ = packResp.Body.Close()
	if !strings.Contains(string(packBytes), "/repository/npm-hosted/") {
		t.Fatalf("expected rewritten tarball url in packument: %s", string(packBytes))
	}

	// 4. Test PyPI Hosted multipart upload (twine) + PEP 503 Simple HTML index
	_, err = cli.CreateRepository(ctx, api.CreateRepositoryRequest{
		Name: "pypi-hosted", Format: "pypi", Type: "hosted", AnonymousRead: true,
	})
	if err != nil {
		t.Fatalf("create pypi-hosted: %v", err)
	}
	whlBytes := []byte("fake-wheel-zip-payload")
	whlSum := sha256.Sum256(whlBytes)
	whlHex := hex.EncodeToString(whlSum[:])

	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	_ = mw.WriteField("name", "My_Cool.Pkg")
	_ = mw.WriteField("version", "0.2.0")
	_ = mw.WriteField("sha256_digest", whlHex)
	fw, _ := mw.CreateFormFile("content", "my_cool_pkg-0.2.0-py3-none-any.whl")
	_, _ = fw.Write(whlBytes)
	_ = mw.Close()

	pypiReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/repository/pypi-hosted/", &mpBuf)
	pypiReq.Header.Set("Authorization", "Bearer "+cli.Token)
	pypiReq.Header.Set("Content-Type", mw.FormDataContentType())
	pypiResp, err := http.DefaultClient.Do(pypiReq)
	if err != nil || (pypiResp.StatusCode != http.StatusOK && pypiResp.StatusCode != http.StatusCreated) {
		t.Fatalf("pypi twine upload failed: err=%v resp=%v", err, pypiResp)
	}
	_ = pypiResp.Body.Close()

	idxResp, err := http.Get(srv.URL + "/repository/pypi-hosted/simple/my-cool-pkg/")
	if err != nil || idxResp.StatusCode != http.StatusOK {
		t.Fatalf("pypi simple index failed: err=%v resp=%v", err, idxResp)
	}
	idxHTML, _ := io.ReadAll(idxResp.Body)
	_ = idxResp.Body.Close()
	if !strings.Contains(string(idxHTML), "#sha256="+whlHex) {
		t.Fatalf("expected PEP 503 #sha256 anchor in HTML, got: %s", string(idxHTML))
	}

	// 5. Test OCI / Docker Distribution v2 mounted at /v2/{repo}/...
	_, err = cli.CreateRepository(ctx, api.CreateRepositoryRequest{
		Name: "docker-hosted", Format: "oci", Type: "hosted", AnonymousRead: true,
	})
	if err != nil {
		t.Fatalf("create docker-hosted: %v", err)
	}
	layerBytes := []byte("oci-layer-bytes")
	layerSum := sha256.Sum256(layerBytes)
	layerDigest := "sha256:" + hex.EncodeToString(layerSum[:])

	blobReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v2/docker-hosted/demo/blobs/uploads/?digest="+layerDigest, bytes.NewReader(layerBytes))
	blobReq.Header.Set("Authorization", "Bearer "+cli.Token)
	blobResp, err := http.DefaultClient.Do(blobReq)
	if err != nil || blobResp.StatusCode != http.StatusCreated {
		t.Fatalf("oci monolithic blob upload failed: err=%v resp=%v", err, blobResp)
	}
	_ = blobResp.Body.Close()

	manifestBytes := []byte(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","layers":[{"digest":"` + layerDigest + `"}]}`)
	manReq, _ := http.NewRequestWithContext(ctx, http.MethodPut, srv.URL+"/v2/docker-hosted/demo/manifests/v1.0", bytes.NewReader(manifestBytes))
	manReq.Header.Set("Authorization", "Bearer "+cli.Token)
	manReq.Header.Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
	manResp, err := http.DefaultClient.Do(manReq)
	if err != nil || manResp.StatusCode != http.StatusCreated {
		t.Fatalf("oci PUT manifest failed: err=%v resp=%v", err, manResp)
	}
	_ = manResp.Body.Close()

	tagsResp, err := http.Get(srv.URL + "/v2/docker-hosted/demo/tags/list")
	if err != nil || tagsResp.StatusCode != http.StatusOK {
		t.Fatalf("oci tags/list failed: err=%v resp=%v", err, tagsResp)
	}
	tagsBody, _ := io.ReadAll(tagsResp.Body)
	_ = tagsResp.Body.Close()
	if !strings.Contains(string(tagsBody), `"v1.0"`) {
		t.Fatalf("expected tag v1.0 in tags/list, got: %s", string(tagsBody))
	}

	// 6. Test Nexus Batch Provision (pull_through_proxy) + Promote Proxy -> Hosted
	var nexusMock *httptest.Server
	nexusMock = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/service/rest/v1/status":
			w.WriteHeader(http.StatusOK)
		case "/service/rest/v1/repositories":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"name": "nx-npm", "format": "npm", "type": "hosted", "url": nexusMock.URL + "/repository/nx-npm"},
				{"name": "nx-pypi", "format": "pypi", "type": "hosted", "url": nexusMock.URL + "/repository/nx-pypi"},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer nexusMock.Close()

	src, err := cli.CreateMigrationSource(ctx, api.CreateMigrationSourceRequest{
		Name: "nx-batch", Driver: "nexus3", BaseURL: nexusMock.URL,
	})
	if err != nil {
		t.Fatalf("create source: %v", err)
	}
	provRes, err := cli.ProvisionFromMigrationSource(ctx, src.ID, api.ProvisionFromSourceRequest{
		Mode: "pull_through_proxy", AnonymousRead: true,
	})
	if err != nil || provRes.Created != 2 {
		t.Fatalf("expected 2 provisioned pull_through_proxy repos, got %+v (%v)", provRes, err)
	}

	promoted, err := cli.PromoteRepository(ctx, provRes.Items[0].RepoID)
	if err != nil || promoted.Type != "hosted" || promoted.Upstream != nil {
		t.Fatalf("promote proxy->hosted failed: %+v (%v)", promoted, err)
	}

	// 7. Test Retention Policy + Blob GC (orphaned blob deleted from DB & FS)
	rawRepo, err := cli.CreateRepository(ctx, api.CreateRepositoryRequest{
		Name: "gc-raw", Format: "raw", Type: "hosted", AnonymousRead: true,
	})
	if err != nil {
		t.Fatalf("create gc-raw: %v", err)
	}
	if err := cli.UploadAsset(ctx, "gc-raw", "v1.bin", strings.NewReader("old-version-bytes"), "application/octet-stream"); err != nil {
		t.Fatalf("upload v1: %v", err)
	}
	time.Sleep(15 * time.Millisecond)
	if err := cli.UploadAsset(ctx, "gc-raw", "v2.bin", strings.NewReader("new-version-bytes"), "application/octet-stream"); err != nil {
		t.Fatalf("upload v2: %v", err)
	}

	if _, err := cli.UpsertRepositoryRetention(ctx, rawRepo.ID, api.UpsertRetentionPolicyRequest{
		Enabled: true, MaxAgeDays: 0, KeepLastVersions: 1,
	}); err != nil {
		t.Fatalf("upsert retention policy: %v", err)
	}
	preview, err := cli.RunRepositoryRetention(ctx, rawRepo.ID, api.RetentionRunRequest{DryRun: true})
	mustV10(t, err)
	retRes, err := cli.RunRepositoryRetention(ctx, rawRepo.ID, api.RetentionRunRequest{PlanID: preview.PlanID})
	if err != nil || retRes.DeletedAssets != 1 {
		t.Fatalf("expected retention to delete 1 old asset, got %+v (%v)", retRes, err)
	}

	gcRes, err := cli.RunBlobGC(ctx, api.BlobGCRequest{DryRun: false, Limit: 100})
	if err != nil || gcRes.DeletedBlobs != 1 || gcRes.ReclaimedBytes != int64(len("old-version-bytes")) {
		t.Fatalf("expected Blob GC to delete 1 orphaned blob, got %+v (%v)", gcRes, err)
	}

	// 8. Test OIDC Provider persistence + Webhook delivery confirmation
	oidcProv, err := cli.UpsertOIDCProvider(ctx, api.UpsertOIDCProviderRequest{
		Name:        "corp-sso",
		IssuerURL:   "https://idp.example.com",
		ClientID:    "arka-web",
		RedirectURL: "http://localhost:8080/auth/oidc/callback",
		DefaultRole: "member",
	})
	if err != nil || oidcProv.Name != "corp-sso" {
		t.Fatalf("upsert oidc provider: %+v (%v)", oidcProv, err)
	}

	// Wait briefly for async webhook delivery goroutines to flush & record in PG.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && webhookHits.Load() == 0 {
		time.Sleep(25 * time.Millisecond)
	}
	if webhookHits.Load() == 0 || !validSig.Load() {
		t.Fatalf("expected HMAC-signed webhook delivery, hits=%d validSig=%v", webhookHits.Load(), validSig.Load())
	}
	whID, _ := domain.ParseWebhookID(wh.ID)
	deliveries, err := pgStore.ListWebhookDeliveries(ctx, whID, 10)
	if err != nil || len(deliveries) == 0 || !deliveries[0].Success {
		t.Fatalf("expected recorded successful webhook delivery in PG, got %+v (%v)", deliveries, err)
	}
}
