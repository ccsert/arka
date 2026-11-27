package e2e

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
	"github.com/ccsert/arka/internal/formats/maven"
	"github.com/ccsert/arka/internal/formats/raw"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/jobs"
	"github.com/ccsert/arka/internal/migration/nexus3"
	"github.com/ccsert/arka/internal/spi"
	fsstore "github.com/ccsert/arka/internal/storage/fs"
	"github.com/ccsert/arka/internal/store/postgres"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestLivePostgresFullStackE2E(t *testing.T) {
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

	// Clean slate for deterministic repeatable E2E runs.
	_, err = pgStore.Pool().Exec(ctx, `
		TRUNCATE TABLE audit_events, migration_jobs, migration_sources, assets, artifacts, blobs,
		               repository_grants, group_members, repositories, api_tokens, users, storage_pools CASCADE
	`)
	if err != nil {
		t.Fatalf("truncate tables: %v", err)
	}

	blobDir := t.TempDir()
	fsCfg, _ := json.Marshal(fsstore.Config{RootDir: blobDir})
	pool, err := pgStore.EnsureDefaultPool(ctx, domain.StoragePool{
		Name:      "default",
		Driver:    "fs",
		Config:    fsCfg,
		IsDefault: true,
	})
	if err != nil {
		t.Fatalf("ensure default pool: %v", err)
	}

	blobReg := spi.NewBlobStoreRegistry()
	blobReg.MustRegister("fs", fsstore.Factory)
	bs, err := blobReg.Build(ctx, pool.Driver, pool.Config)
	if err != nil {
		t.Fatalf("build fs blob store: %v", err)
	}

	fmtReg := spi.NewFormatRegistry()
	fmtReg.MustRegister(raw.New())
	fmtReg.MustRegister(maven.New())

	migReg := spi.NewMigrationSourceRegistry()
	migReg.MustRegister(nexus3.New())

	authSvc := auth.NewService(pgStore, "e2e-signing-key", time.Hour)
	bus := events.NewBus()

	var arkaSrv *httptest.Server
	kernel := core.NewKernel(core.KernelOptions{
		Store:            pgStore,
		Formats:          fmtReg,
		BlobStores:       blobReg,
		MigrationDrivers: migReg,
		JobEnqueuer:      pgStore,
		Auth:             authSvc,
		Events:           bus,
		BaseURL:          "http://arka.local",
		DefaultPoolID:    pool.ID,
		DefaultBlobStore: bs,
	})
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = kernel.Shutdown(shutCtx)
	}()

	worker := jobs.NewWorker(jobs.Options{Store: pgStore, Repositories: kernel, PollInterval: 20 * time.Millisecond})
	worker.Start()
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := worker.Shutdown(shutCtx); err != nil {
			t.Errorf("shut down migration worker: %v", err)
		}
	}()

	if err := kernel.BootstrapAdmin(ctx, "admin", "super-secret-pass"); err != nil {
		t.Fatalf("bootstrap admin: %v", err)
	}

	apiSrv := httpapi.NewServer(httpapi.ServerOptions{Kernel: kernel})
	arkaSrv = httptest.NewServer(apiSrv.Handler())
	defer arkaSrv.Close()

	cli := client.New(arkaSrv.URL, "")

	// 1. Health & Login & RFC 9457 Error check
	health, err := cli.GetHealth(ctx)
	if err != nil || health.Status != "ok" {
		t.Fatalf("health failed: %+v %v", health, err)
	}

	// Verify invalid login returns RFC 9457 with non-empty requestId.
	if _, err := cli.Login(ctx, api.LoginRequest{Username: "admin", Password: "wrong-password"}); err == nil || !strings.Contains(err.Error(), "unauthorized") || !strings.Contains(err.Error(), "requestId=") {
		t.Fatalf("expected structured RFC 9457 unauthorized error with requestId, got: %v", err)
	}

	loginRes, err := cli.Login(ctx, api.LoginRequest{Username: "admin", Password: "super-secret-pass"})
	if err != nil || loginRes.Token == "" {
		t.Fatalf("admin login failed: %v", err)
	}
	cli.Token = loginRes.Token

	// 2. Dynamic format discovery
	formats, err := cli.ListFormats(ctx)
	if err != nil || len(formats.Items) != 2 {
		t.Fatalf("expected 2 registered formats (maven, raw), got %+v (%v)", formats, err)
	}

	// 3. Create API token and verify Basic Auth with API Token (Nexus/Maven drop-in ergonomics)
	var tokResp api.CreateAPITokenResponse
	{
		body, _ := json.Marshal(api.CreateAPITokenRequest{Name: "ci-bot", ExpiresInDays: 30})
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, arkaSrv.URL+"/api/v1/tokens", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+cli.Token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil || resp.StatusCode != http.StatusCreated {
			t.Fatalf("create api token failed: %v", err)
		}
		_ = json.NewDecoder(resp.Body).Decode(&tokResp)
		_ = resp.Body.Close()
		if !strings.HasPrefix(tokResp.Plaintext, "arkat_") {
			t.Fatalf("expected arkat_ prefix, got %q", tokResp.Plaintext)
		}
	}

	// 4. Maven 2 Hosted: upload JAR via Basic Auth (token as password), check GAV indexing & auto-synthesized .sha1
	mavenHosted, err := cli.CreateRepository(ctx, api.CreateRepositoryRequest{
		Name:          "maven-releases",
		Format:        "maven",
		Type:          "hosted",
		AnonymousRead: true,
	})
	if err != nil {
		t.Fatalf("create maven-releases: %v", err)
	}

	jarPayload := []byte("PK\x03\x04dummy-maven-jar-bytes")
	jarSHA1 := sha1Hex(jarPayload)
	jarPath := "com/acme/demo/1.0.0/demo-1.0.0.jar"

	putReq, _ := http.NewRequestWithContext(ctx, http.MethodPut, arkaSrv.URL+"/repository/maven-releases/"+jarPath, bytes.NewReader(jarPayload))
	putReq.SetBasicAuth("admin", tokResp.Plaintext)
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil || putResp.StatusCode != http.StatusCreated {
		t.Fatalf("maven PUT failed: %v (status=%v)", err, putResp)
	}
	_ = putResp.Body.Close()

	// Verify auto-synthesized .sha1 sidecar matches real SHA1!
	sha1Resp, err := http.Get(arkaSrv.URL + "/repository/maven-releases/" + jarPath + ".sha1")
	if err != nil || sha1Resp.StatusCode != http.StatusOK {
		t.Fatalf("maven auto .sha1 failed: %v", err)
	}
	gotSHA1, _ := io.ReadAll(sha1Resp.Body)
	_ = sha1Resp.Body.Close()
	if strings.TrimSpace(string(gotSHA1)) != jarSHA1 {
		t.Fatalf("auto-synthesized .sha1 mismatch: got %q, want %q", string(gotSHA1), jarSHA1)
	}

	// Verify uploading a mismatched .sha1 sidecar is rejected with 400!
	badShaReq, _ := http.NewRequestWithContext(ctx, http.MethodPut, arkaSrv.URL+"/repository/maven-releases/"+jarPath+".sha1", strings.NewReader("0000000000000000000000000000000000000000"))
	badShaReq.SetBasicAuth("admin", tokResp.Plaintext)
	badShaResp, err := http.DefaultClient.Do(badShaReq)
	if err != nil || badShaResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on mismatched maven .sha1 upload, got %v (%v)", badShaResp.StatusCode, err)
	}
	_ = badShaResp.Body.Close()

	// Verify GAV coordinate was indexed in artifacts table.
	arts, totalArts, err := pgStore.ListArtifacts(ctx, domain.RepoID{}, "", 10, 0)
	_ = arts
	_ = totalArts
	repoID, _ := domain.ParseRepoID(mavenHosted.ID)
	mavenArts, mavenArtTotal, err := pgStore.ListArtifacts(ctx, repoID, "demo", 10, 0)
	if err != nil || mavenArtTotal != 1 || mavenArts[0].Namespace != "com.acme" || mavenArts[0].Name != "demo" || mavenArts[0].Version != "1.0.0" {
		t.Fatalf("expected indexed GAV com.acme:demo:1.0.0, got total=%d items=%+v err=%v", mavenArtTotal, mavenArts, err)
	}

	// 5. Raw Proxy (pull-through caching from upstream) + Group + Fail-Closed RBAC verification
	upstreamHits := 0
	upstreamSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits++
		if r.URL.Path == "/upstream/tool-1.0.bin" {
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte("proxied-binary-payload"))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer upstreamSrv.Close()

	rawProxy, err := cli.CreateRepository(ctx, api.CreateRepositoryRequest{
		Name:          "raw-proxy-private",
		Format:        "raw",
		Type:          "proxy",
		AnonymousRead: false, // private member!
		Upstream: &api.UpstreamConfigInput{
			URL:                upstreamSrv.URL,
			PullThroughPersist: true,
		},
	})
	if err != nil {
		t.Fatalf("create raw-proxy-private: %v", err)
	}

	_, err = cli.CreateRepository(ctx, api.CreateRepositoryRequest{
		Name:          "raw-group",
		Format:        "raw",
		Type:          "group",
		AnonymousRead: true, // group is public, but its member raw-proxy-private is private!
		MemberIDs:     []string{rawProxy.ID},
	})
	if err != nil {
		t.Fatalf("create raw-group: %v", err)
	}

	// Fail-Closed RBAC check: anonymous user MUST NOT read private group member through public group!
	anonResp, err := http.Get(arkaSrv.URL + "/repository/raw-group/upstream/tool-1.0.bin")
	if err != nil || anonResp.StatusCode != http.StatusNotFound {
		t.Fatalf("RBAC FAIL-CLOSED VIOLATION: anonymous read through group returned %d (expected 404)", anonResp.StatusCode)
	}
	_ = anonResp.Body.Close()

	// Admin CAN read through group -> triggers proxy pull-through -> caches locally!
	for attempt := 1; attempt <= 2; attempt++ {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, arkaSrv.URL+"/repository/raw-group/upstream/tool-1.0.bin", nil)
		req.Header.Set("Authorization", "Bearer "+cli.Token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("group read attempt %d failed: %v (status=%v)", attempt, err, resp)
		}
		data, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if string(data) != "proxied-binary-payload" {
			t.Fatalf("unexpected proxy payload: %q", string(data))
		}
	}
	if upstreamHits != 1 {
		t.Fatalf("expected exactly 1 upstream hit due to local cache, got %d", upstreamHits)
	}

	// 6. Nexus 3 Migration End-to-End (discover -> checksum-verified sync -> idempotent re-run)
	migPayload1 := []byte("nexus-migrated-artifact-v1")
	migPayload2 := []byte("nexus-migrated-artifact-v2")
	var nexusMock *httptest.Server
	nexusMock = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/service/rest/v1/status":
			w.WriteHeader(http.StatusOK)
		case "/service/rest/v1/repositories":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"name": "legacy-maven", "format": "maven2", "type": "hosted", "url": nexusMock.URL + "/repository/legacy-maven"},
				{"name": "legacy-docker", "format": "docker", "type": "hosted", "url": nexusMock.URL + "/repository/legacy-docker"},
			})
		case "/service/rest/v1/assets":
			tok := r.URL.Query().Get("continuationToken")
			if tok == "" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"items": []map[string]any{
						{
							"path":        "org/legacy/lib/1.0.0/lib-1.0.0.jar",
							"downloadUrl": nexusMock.URL + "/repository/legacy-maven/org/legacy/lib/1.0.0/lib-1.0.0.jar",
							"contentType": "application/java-archive",
							"fileSize":    len(migPayload1),
							"checksum":    map[string]string{"sha256": sha256Hex(migPayload1)},
						},
					},
					"continuationToken": "page-2",
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{
					{
						"path":        "org/legacy/lib/2.0.0/lib-2.0.0.jar",
						"downloadUrl": nexusMock.URL + "/repository/legacy-maven/org/legacy/lib/2.0.0/lib-2.0.0.jar",
						"contentType": "application/java-archive",
						"fileSize":    len(migPayload2),
						"checksum":    map[string]string{"sha256": sha256Hex(migPayload2)},
					},
				},
				"continuationToken": "",
			})
		case "/repository/legacy-maven/org/legacy/lib/1.0.0/lib-1.0.0.jar":
			_, _ = w.Write(migPayload1)
		case "/repository/legacy-maven/org/legacy/lib/2.0.0/lib-2.0.0.jar":
			_, _ = w.Write(migPayload2)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer nexusMock.Close()

	src, err := cli.CreateMigrationSource(ctx, api.CreateMigrationSourceRequest{
		Name:     "old-nexus",
		Driver:   "nexus3",
		BaseURL:  nexusMock.URL,
		Username: "admin",
		Password: "secret",
	})
	if err != nil {
		t.Fatalf("create migration source: %v", err)
	}

	discovered, err := cli.DiscoverMigrationSourceRepositories(ctx, src.ID)
	if err != nil || len(discovered.Items) != 2 {
		t.Fatalf("discover failed: %+v (%v)", discovered, err)
	}
	if !discovered.Items[0].Supported || discovered.Items[1].Supported {
		t.Fatalf("expected maven supported=true and docker/oci supported=false in phase 1, got %+v", discovered.Items)
	}

	job1, err := cli.StartMigrationJob(ctx, api.StartMigrationJobRequest{
		SourceID:       src.ID,
		SourceRepoName: "legacy-maven",
		TargetRepoID:   mavenHosted.ID,
	})
	if err != nil {
		t.Fatalf("start migration job 1: %v", err)
	}
	done1 := waitForMigrationJob(t, ctx, cli, job1.ID)
	if done1.Status != "completed" || done1.ImportedCount != 2 || done1.FailedCount != 0 {
		t.Fatalf("unexpected migration job 1 outcome: %+v", done1)
	}

	// Re-run migration: must be 100% idempotent (2 skipped, 0 imported)!
	job2, err := cli.StartMigrationJob(ctx, api.StartMigrationJobRequest{
		SourceID:       src.ID,
		SourceRepoName: "legacy-maven",
		TargetRepoID:   mavenHosted.ID,
	})
	if err != nil {
		t.Fatalf("start migration job 2: %v", err)
	}
	done2 := waitForMigrationJob(t, ctx, cli, job2.ID)
	if done2.Status != "completed" || done2.SkippedCount != 2 || done2.ImportedCount != 0 {
		t.Fatalf("expected idempotent 2 skipped / 0 imported, got: %+v", done2)
	}

	// Download migrated JAR directly via Nexus-compatible URL!
	dlResp, err := http.Get(arkaSrv.URL + "/repository/maven-releases/org/legacy/lib/2.0.0/lib-2.0.0.jar")
	if err != nil || dlResp.StatusCode != http.StatusOK {
		t.Fatalf("download migrated jar failed: %v", err)
	}
	dlBytes, _ := io.ReadAll(dlResp.Body)
	_ = dlResp.Body.Close()
	if !bytes.Equal(dlBytes, migPayload2) {
		t.Fatalf("migrated jar content mismatch")
	}

	// 7. Verify Overview Stats & EventBus Audit Log recorded everything cleanly.
	overview, err := cli.GetOverview(ctx)
	if err != nil {
		t.Fatalf("overview failed: %v", err)
	}
	// Reindex writes maven-metadata.xml with three checksum sidecars for each of two Maven artifacts.
	if overview.Repositories != 3 || overview.Assets != 4+2*4 || overview.Artifacts != 4 {
		t.Fatalf("unexpected overview stats: %+v", overview)
	}
	audits, auditTotal, err := pgStore.ListAuditEvents(ctx, 50, 0)
	if err != nil || auditTotal < 5 || len(audits) < 5 {
		t.Fatalf("expected audit events recorded via EventBus, got total=%d err=%v", auditTotal, err)
	}
}

func waitForMigrationJob(t *testing.T, ctx context.Context, cli *client.Client, jobID string) api.MigrationJob {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		list, err := cli.ListMigrationJobs(ctx, nil)
		if err != nil {
			t.Fatalf("list migration jobs: %v", err)
		}
		for _, j := range list.Items {
			if j.ID == jobID && (j.Status == "completed" || j.Status == "failed" || j.Status == "canceled") {
				return j
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for migration job %s", jobID)
	return api.MigrationJob{}
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func sha1Hex(b []byte) string {
	s := sha1.Sum(b)
	return hex.EncodeToString(s[:])
}
