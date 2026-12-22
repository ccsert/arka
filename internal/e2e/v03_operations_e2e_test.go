package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/events"
	"github.com/ccsert/arka/internal/formats/apt"
	"github.com/ccsert/arka/internal/formats/helm"
	"github.com/ccsert/arka/internal/formats/maven"
	"github.com/ccsert/arka/internal/formats/ohpm"
	"github.com/ccsert/arka/internal/formats/raw"
	"github.com/ccsert/arka/internal/formats/rpm"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/jobs"
	"github.com/ccsert/arka/internal/retention"
	"github.com/ccsert/arka/internal/signing"
	"github.com/ccsert/arka/internal/spi"
	azurestore "github.com/ccsert/arka/internal/storage/azure"
	fsstore "github.com/ccsert/arka/internal/storage/fs"
	gcsstore "github.com/ccsert/arka/internal/storage/gcs"
	s3store "github.com/ccsert/arka/internal/storage/s3"
	"github.com/ccsert/arka/internal/store/postgres"
	"github.com/ccsert/arka/internal/webhooks"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
	"github.com/google/uuid"
)

type operationsFixture struct {
	ctx                context.Context
	db, peer           *postgres.Store
	kernel, peerKernel *core.Kernel
	auth               *client.Client
	retention          *retention.Service
	dispatch           *webhooks.Dispatcher
	defaultPool        domain.StoragePool
	root               string
}

func newOperationsFixture(t *testing.T) operationsFixture {
	return newOperationsFixtureWithWebhookPolicy(t, false)
}

func newOperationsFixtureWithWebhookPolicy(t *testing.T, allowPrivateNetworks bool) operationsFixture {
	t.Helper()
	dsn := os.Getenv("ARKA_E2E_DATABASE_URL")
	if dsn == "" {
		t.Skip("set ARKA_E2E_DATABASE_URL for live PostgreSQL operations tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	t.Cleanup(cancel)
	blobs := spi.NewBlobStoreRegistry()
	blobs.MustRegister("fs", fsstore.Factory)
	blobs.MustRegister("s3", s3store.Factory)
	blobs.MustRegister("azure_blob", azurestore.Factory)
	blobs.MustRegisterWithIdentity("gcs", gcsstore.Factory, gcsstore.BackendIdentity)
	db, err := postgres.OpenWithBlobStoreRegistry(ctx, dsn, blobs)
	mustOperations(t, err)
	t.Cleanup(db.Close)
	peer, err := postgres.OpenWithBlobStoreRegistry(ctx, dsn, blobs)
	mustOperations(t, err)
	t.Cleanup(peer.Close)
	mustOperations(t, db.Migrate(ctx))
	_, err = db.Pool().Exec(ctx, `
		TRUNCATE async_jobs, scheduler_leases, storage_pools, users, audit_events, webhooks, migration_sources CASCADE
	`)
	mustOperations(t, err)
	root := t.TempDir()
	config, err := json.Marshal(fsstore.Config{RootDir: root})
	mustOperations(t, err)
	pool, err := db.EnsureDefaultPool(ctx, domain.StoragePool{Name: "ops-default", Driver: "fs", Config: config})
	mustOperations(t, err)
	formats := spi.NewFormatRegistry()
	formats.MustRegister(raw.New())
	formats.MustRegister(maven.New())
	formats.MustRegister(helm.New())
	formats.MustRegister(apt.New())
	formats.MustRegister(rpm.New())
	formats.MustRegister(ohpm.New())
	bus := events.NewBus()
	authentication := auth.NewService(db, "operations-e2e-key", time.Hour)
	signer := signing.NewService(db)
	server := httptest.NewUnstartedServer(nil)
	kernel := core.NewKernel(core.KernelOptions{
		Store: db, Auth: authentication, Formats: formats, BlobStores: blobs, Events: bus, JobEnqueuer: db, DefaultPoolID: pool.ID,
		MetadataSigner: signer, BaseURL: "http://" + server.Listener.Addr().String(),
	})
	peerKernel := core.NewKernel(core.KernelOptions{
		Store: peer, Auth: auth.NewService(peer, "operations-e2e-key", time.Hour), Formats: formats, BlobStores: blobs, JobEnqueuer: peer, DefaultPoolID: pool.ID,
	})
	t.Cleanup(func() {
		mustOperations(t, kernel.Shutdown(context.Background()))
		mustOperations(t, peerKernel.Shutdown(context.Background()))
	})
	mustOperations(t, kernel.BootstrapAdmin(ctx, "admin", "operations-test-password"))
	dispatch := webhooks.NewDispatcher(db, allowPrivateNetworks)
	dispatch.SetEnqueuer(db)
	dispatch.Attach(bus)
	t.Cleanup(func() { mustOperations(t, dispatch.Shutdown(context.Background())) })
	retentionSvc := retention.NewService(db, db, db, kernel.ResolveBlobStore, bus)
	retentionSvc.SetLocker(db)
	retentionSvc.SetSemanticRuntime(kernel)
	server.Config.Handler = httpapi.NewServer(httpapi.ServerOptions{
		Kernel: kernel, Operations: db, Enterprise: db, Webhooks: dispatch, Retention: retentionSvc, ReplicaID: "replica-a",
		Security: db, SigningService: signer,
	}).Handler()
	server.Start()
	t.Cleanup(server.Close)
	cli := client.New(server.URL, "")
	login, err := cli.Login(ctx, api.LoginRequest{Username: "admin", Password: "operations-test-password"})
	mustOperations(t, err)
	cli.Token = login.Token
	return operationsFixture{ctx, db, peer, kernel, peerKernel, cli, retentionSvc, dispatch, pool, root}
}

func TestLivePostgresV03Operations(t *testing.T) {
	f := newOperationsFixture(t)
	t.Run("concurrent claims exactly once and stale claim fenced", f.testConcurrentClaims)
	t.Run("scheduler lease and advisory lock exclude other replicas", f.testDistributedLocks)
	t.Run("storage pool CRUD hot reload and default persistence", f.testStoragePools)
	t.Run("RustFS secret preservation and live connectivity", f.testRustFS)
	t.Run("S3 pool authentication mode transitions", f.testS3AuthModes)
	t.Run("quota concurrent writes replacement and audit", f.testQuota)
	t.Run("readiness and structured 503", f.testReadiness)

	worker := jobs.NewWorker(jobs.Options{Store: f.db, Maintenance: f.retention, Repositories: f.kernel, Webhooks: f.dispatch,
		ReplicaID: "ops-e2e", Concurrency: 3, PollInterval: 20 * time.Millisecond, LeaseTTL: 2 * time.Second})
	worker.Start()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		mustOperations(t, worker.Shutdown(ctx))
	})
	t.Run("job backoff dead letter manual retry and cancel", f.testJobLifecycle)
	t.Run("metadata reindex and blob GC", f.testReindexAndGC)
}

func (f operationsFixture) testConcurrentClaims(t *testing.T) {
	const jobCount = 28
	for range jobCount {
		_, err := f.db.EnqueueAsyncJob(f.ctx, domain.AsyncJob{Kind: domain.JobKindBlobGC})
		mustOperations(t, err)
	}
	claims := make(chan domain.AsyncJobID, jobCount*2)
	var wg sync.WaitGroup
	for i := range 8 {
		store := f.db
		if i%2 == 1 {
			store = f.peer
		}
		wg.Go(func() {
			for {
				job, ok, err := store.ClaimNextAsyncJob(f.ctx, fmt.Sprintf("parallel-%d", i), time.Minute)
				if err != nil {
					t.Error(err)
					return
				}
				if !ok {
					return
				}
				claims <- job.ID
				if err := store.CompleteAsyncJob(spi.JobLeaseContext(f.ctx, job), job.ID, nil); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	wg.Wait()
	close(claims)
	seen := make(map[domain.AsyncJobID]bool)
	for id := range claims {
		if seen[id] {
			t.Fatalf("duplicate claim %s", id)
		}
		seen[id] = true
	}
	if len(seen) != jobCount {
		t.Fatalf("claimed %d/%d", len(seen), jobCount)
	}
	queued, err := f.db.EnqueueAsyncJob(f.ctx, domain.AsyncJob{Kind: domain.JobKindBlobGC})
	mustOperations(t, err)
	stale, ok, err := f.db.ClaimNextAsyncJob(f.ctx, "previous", 10*time.Millisecond)
	mustOperations(t, err)
	if !ok || stale.ID != queued.ID {
		t.Fatalf("first claim: %+v", stale)
	}
	time.Sleep(25 * time.Millisecond)
	reclaimed, ok, err := f.peer.ClaimNextAsyncJob(f.ctx, "current", time.Second)
	mustOperations(t, err)
	if !ok || reclaimed.ID != stale.ID || reclaimed.Attempts != 2 {
		t.Fatalf("expired lease was not reclaimed: %+v", reclaimed)
	}
	err = f.db.CompleteAsyncJob(spi.JobLeaseContext(f.ctx, stale), stale.ID, nil)
	if !domain.IsCode(err, domain.ErrCodeConflict) {
		t.Fatalf("stale completion returned %v", err)
	}
	mustOperations(t, f.peer.CompleteAsyncJob(spi.JobLeaseContext(f.ctx, reclaimed), reclaimed.ID, nil))
}

func (f operationsFixture) testDistributedLocks(t *testing.T) {
	for _, entry := range []struct {
		owner string
		want  bool
	}{{"replica-a", true}, {"replica-b", false}, {"replica-a", true}} {
		ok, err := f.peer.TryAcquireLease(f.ctx, "schedule:test", entry.owner, time.Second)
		mustOperations(t, err)
		if ok != entry.want {
			t.Fatalf("lease for %s: %t", entry.owner, ok)
		}
	}
	finished := errors.New("callback ended")
	lockCtx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	acquired, err := f.db.TryWithAdvisoryLock(lockCtx, "operations-test", func(context.Context) error {
		ok, err := f.peer.TryWithAdvisoryLock(f.ctx, "operations-test", func(context.Context) error {
			return errors.New("second replica entered locked region")
		})
		if ok || err != nil {
			t.Errorf("lock exclusivity: %v, %v", ok, err)
		}
		cancel()
		return finished
	})
	if !acquired || !errors.Is(err, finished) {
		t.Fatalf("first advisory lock: %v, %v", acquired, err)
	}
	acquired, err = f.peer.TryWithAdvisoryLock(f.ctx, "operations-test", func(context.Context) error { return nil })
	mustOperations(t, err)
	if !acquired {
		t.Fatal("canceled callback left its session lock held")
	}
}

func (f operationsFixture) testStoragePools(t *testing.T) {
	oldRoot, newRoot := t.TempDir(), t.TempDir()
	pool, err := f.auth.CreateStoragePool(f.ctx, api.CreateStoragePoolRequest{Name: "ops-backup", Driver: "fs", RootDir: oldRoot, IsDefault: true})
	mustOperations(t, err)
	t.Cleanup(func() {
		yes := true
		_, err := f.auth.UpdateStoragePool(f.ctx, f.defaultPool.ID.String(), api.UpdateStoragePoolRequest{IsDefault: &yes})
		mustOperations(t, err)
	})
	got, err := f.auth.GetStoragePool(f.ctx, pool.ID)
	mustOperations(t, err)
	if !got.IsDefault || got.Config.RootDir != oldRoot {
		t.Fatalf("created pool: %+v", got)
	}
	all, err := f.auth.ListStoragePools(f.ctx)
	mustOperations(t, err)
	if all.Total != 2 || all.Items[0].ID != pool.ID || all.Items[1].IsDefault {
		t.Fatalf("default transition: %+v", all)
	}
	persisted, err := f.peer.EnsureDefaultPool(f.ctx, domain.StoragePool{Name: "from-new-replica", Driver: "fs"})
	mustOperations(t, err)
	if persisted.ID.String() != pool.ID {
		t.Fatalf("bootstrap changed persisted default: %+v", persisted)
	}
	if err := f.auth.DeleteStoragePool(f.ctx, pool.ID); !operationProblem(err, 409, "invalid_state") {
		t.Fatalf("default pool deletion: %v", err)
	}
	poolID, err := domain.ParsePoolID(pool.ID)
	mustOperations(t, err)
	for _, k := range []*core.Kernel{f.kernel, f.peerKernel} {
		_, err := k.ResolveBlobStore(f.ctx, poolID)
		mustOperations(t, err)
	}
	got, err = f.auth.UpdateStoragePool(f.ctx, pool.ID, api.UpdateStoragePoolRequest{RootDir: &newRoot})
	mustOperations(t, err)
	if got.Config.RootDir != newRoot {
		t.Fatalf("updated pool: %+v", got)
	}
	// A second replica observes the new default when no explicit pool is selected.
	actor := domain.Principal{Username: "admin", Role: domain.RoleAdmin, Authenticated: true}
	repo, err := f.peerKernel.CreateRepository(f.ctx, actor, core.CreateRepositoryInput{Name: "pool-routed", Type: domain.RepoTypeHosted, Format: "raw"})
	mustOperations(t, err)
	if repo.PoolID != poolID {
		t.Fatalf("peer selected old default: %s", repo.PoolID)
	}
	bs, err := f.kernel.ResolveBlobStore(f.ctx, poolID)
	mustOperations(t, err)
	digest, err := bs.Put(f.ctx, strings.NewReader("hot reload probe"))
	mustOperations(t, err)
	newStore, err := fsstore.New(newRoot)
	mustOperations(t, err)
	exists, err := newStore.Exists(f.ctx, digest.SHA256)
	mustOperations(t, err)
	if !exists {
		t.Fatal("hot reload wrote to old storage root")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		peerStore, err := f.peerKernel.ResolveBlobStore(f.ctx, poolID)
		mustOperations(t, err)
		exists, err := peerStore.Exists(f.ctx, digest.SHA256)
		mustOperations(t, err)
		if exists {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("peer pool cache did not refresh")
		}
		time.Sleep(50 * time.Millisecond)
	}
	probe, err := f.auth.TestStoragePool(f.ctx, pool.ID)
	mustOperations(t, err)
	if !probe.OK {
		t.Fatalf("pool connectivity: %+v", probe)
	}
	yes := true
	_, err = f.auth.UpdateStoragePool(f.ctx, f.defaultPool.ID.String(), api.UpdateStoragePoolRequest{IsDefault: &yes})
	mustOperations(t, err)
	if err := f.auth.DeleteStoragePool(f.ctx, pool.ID); !operationProblem(err, 409, "conflict") {
		t.Fatalf("referenced pool deletion: %v", err)
	}
	mustOperations(t, f.db.DeleteRepository(f.ctx, repo.ID))
	mustOperations(t, f.auth.DeleteStoragePool(f.ctx, pool.ID))
}

func (f operationsFixture) testRustFS(t *testing.T) {
	endpoint := os.Getenv("ARKA_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("set ARKA_TEST_S3_ENDPOINT for live RustFS pool test")
	}
	access, secret := os.Getenv("ARKA_TEST_S3_ACCESS_KEY"), os.Getenv("ARKA_TEST_S3_SECRET_KEY")
	if access == "" {
		access = "arka-rustfs"
	}
	if secret == "" {
		secret = "arka-rustfs-dev-password"
	}
	in := api.CreateStoragePoolRequest{Name: "ops-rustfs", Driver: "s3", Endpoint: endpoint,
		Bucket: "arka-ops-" + uuid.NewString(), AccessKey: access, SecretKey: secret}
	pool, err := f.auth.CreateStoragePool(f.ctx, in)
	mustOperations(t, err)
	newName := "ops-rustfs-renamed"
	pool, err = f.auth.UpdateStoragePool(f.ctx, pool.ID, api.UpdateStoragePoolRequest{Name: &newName})
	mustOperations(t, err)
	result, err := f.auth.GetStoragePool(f.ctx, pool.ID)
	mustOperations(t, err)
	raw, err := json.Marshal(result)
	mustOperations(t, err)
	if result.Name != newName || !result.Config.HasAccessKey || !result.Config.HasSecretKey ||
		bytes.Contains(raw, []byte(`"accessKey"`)) || bytes.Contains(raw, []byte(`"secretKey"`)) ||
		strings.Contains(string(raw), access) || strings.Contains(string(raw), secret) {
		t.Fatalf("storage pool response did not preserve or redact credentials")
	}
	probe, err := f.auth.TestStoragePool(f.ctx, pool.ID)
	mustOperations(t, err)
	if !probe.OK {
		t.Fatalf("RustFS pool probe failed after PATCH: %+v", probe)
	}
	mustOperations(t, f.auth.DeleteStoragePool(f.ctx, pool.ID))
}

func (f operationsFixture) testQuota(t *testing.T) {
	repo, err := f.auth.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "ops-quota", Type: "hosted", Format: "raw",
		AnonymousRead: true, QuotaBytes: 10, QuotaWarnPercent: 60})
	mustOperations(t, err)
	statuses := make(chan int, 2)
	var wg sync.WaitGroup
	for _, path := range []string{"first", "second"} {
		wg.Go(func() { statuses <- f.put(t, repo.Name, path, []byte("123456"), "") })
	}
	wg.Wait()
	close(statuses)
	codes := make(map[int]int)
	for status := range statuses {
		codes[status]++
	}
	if codes[201] != 1 || codes[507] != 1 {
		t.Fatalf("expected exactly one upload and one hard-cap rejection, got %v", codes)
	}
	assets, err := f.auth.ListRepositoryAssets(f.ctx, repo.ID, &client.ListRepositoryAssetsParams{Limit: new(5)})
	mustOperations(t, err)
	if len(assets.Items) != 1 {
		t.Fatalf("assets after competing writes: %+v", assets)
	}
	if status := f.put(t, repo.Name, assets.Items[0].Path, []byte("1234567890"), ""); status != http.StatusCreated {
		t.Fatalf("replacement within quota returned %d", status)
	}
	out := operationsGET[api.Repository](t, f, "/api/v1/repositories/"+repo.ID, http.StatusOK)
	if out.QuotaStatus != "warning" || out.QuotaUsagePercent != 100 || out.TotalBytes != 10 || out.QuotaWarnPercent != 60 {
		t.Fatalf("quota API: %+v", out)
	}
	var audits int
	err = f.db.Pool().QueryRow(f.ctx, `SELECT COUNT(DISTINCT action) FROM audit_events
		WHERE action IN ('repository.quota.warning','repository.quota.exceeded') AND resource_id = $1`, repo.ID).Scan(&audits)
	mustOperations(t, err)
	if audits != 2 {
		t.Fatalf("expected warning and exceeded audit events, got %d", audits)
	}
}

func (f operationsFixture) testReadiness(t *testing.T) {
	anonymous := client.New(f.auth.BaseURL, "")
	r, err := anonymous.Ready(f.ctx)
	mustOperations(t, err)
	if r.Status != "ready" || r.ReplicaID != "replica-a" || len(r.Checks) != 2 || r.Checks[0].Status != "ok" || r.Checks[1].Status != "ok" {
		t.Fatalf("readiness response: %+v", r)
	}
	unavailable := filepath.Join(t.TempDir(), "renamed-pool")
	mustOperations(t, os.Rename(f.root, unavailable))
	t.Cleanup(func() { mustOperations(t, os.Rename(unavailable, f.root)) })
	r, err = anonymous.Ready(f.ctx)
	if !operationProblem(err, 503, "storage_error") || r.Status != "not_ready" || r.Checks[1].Status != "error" {
		t.Fatalf("not-ready response: %+v, %v", r, err)
	}
}

func (f operationsFixture) testJobLifecycle(t *testing.T) {
	repo, err := f.auth.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "ops-retention", Type: "hosted", Format: "raw"})
	mustOperations(t, err)
	_, err = f.auth.EnqueueJob(f.ctx, api.EnqueueJobRequest{Kind: "retention_run", RepoID: repo.ID})
	expectArkaStatus(t, err, http.StatusConflict)
	queued, err := f.auth.EnqueueJob(f.ctx, api.EnqueueJobRequest{Kind: "retention_run", RepoID: repo.ID, MaxAttempts: 2, DryRun: true})
	mustOperations(t, err)
	retrying := f.awaitJob(t, queued.ID, func(j api.AsyncJob) bool { return j.Status == "queued" && j.Attempts == 1 })
	if delay := retrying.RunAfter.Sub(retrying.UpdatedAt); delay < 4*time.Second || delay > 6*time.Second {
		t.Fatalf("first retry delay %s", delay)
	}
	dead := f.awaitJob(t, queued.ID, func(j api.AsyncJob) bool { return j.Status == "dead_letter" })
	if dead.Attempts != 2 || dead.LastError == "" || dead.CompletedAt == nil {
		t.Fatalf("dead letter: %+v", dead)
	}
	_, err = f.auth.UpsertRepositoryRetention(f.ctx, repo.ID, api.UpsertRetentionPolicyRequest{Enabled: true, KeepLastVersions: 1})
	mustOperations(t, err)
	retried, err := f.auth.RetryJob(f.ctx, dead.ID)
	mustOperations(t, err)
	if retried.Status != "queued" || retried.Attempts != 0 {
		t.Fatalf("manual retry: %+v", retried)
	}
	done := f.awaitJob(t, dead.ID, func(j api.AsyncJob) bool { return j.Status == "succeeded" })
	if done.Attempts != 1 || !bytes.Contains(done.Result, []byte(repo.ID)) {
		t.Fatalf("successful retry: %+v", done)
	}
	list, err := f.auth.ListJobs(f.ctx, &client.ListJobsParams{Kind: new("retention_run"), Status: new("succeeded"), RepoID: &repo.ID, Limit: new(1)})
	mustOperations(t, err)
	if list.Total != 1 || len(list.Items) != 1 || list.Items[0].ID != done.ID {
		t.Fatalf("filtered job list: %+v", list)
	}
	later, err := f.db.EnqueueAsyncJob(f.ctx, domain.AsyncJob{Kind: domain.JobKindBlobGC, RunAfter: time.Now().Add(time.Hour)})
	mustOperations(t, err)
	canceled, err := f.auth.CancelJob(f.ctx, later.ID.String())
	mustOperations(t, err)
	if canceled.Status != "canceled" || canceled.Attempts != 0 {
		t.Fatalf("cancel queued job: %+v", canceled)
	}
}

func (f operationsFixture) testReindexAndGC(t *testing.T) {
	mvn, err := f.auth.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "ops-maven", Type: "hosted", Format: "maven", AnonymousRead: true})
	mustOperations(t, err)
	if status := f.put(t, mvn.Name, "com/arka/demo/1.2.3/demo-1.2.3.jar", []byte("jar"), ""); status != http.StatusCreated {
		t.Fatalf("Maven upload returned %d", status)
	}
	helmRepo, err := f.auth.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "ops-helm", Type: "hosted", Format: "helm", AnonymousRead: true})
	mustOperations(t, err)
	if status := f.put(t, helmRepo.Name, "charts/sample-1.2.3.tgz", buildChartTGZ(t, "sample", "1.2.3"), "application/gzip"); status != http.StatusCreated {
		t.Fatalf("Helm chart upload returned %d", status)
	}
	for _, tc := range []struct{ repo, path, expect string }{
		{mvn.ID, "com/arka/demo/maven-metadata.xml", "<version>1.2.3</version>"},
		{helmRepo.ID, "index.yaml", "charts/sample-1.2.3.tgz"},
	} {
		queued, err := f.auth.EnqueueJob(f.ctx, api.EnqueueJobRequest{Kind: "metadata_reindex", RepoID: tc.repo})
		mustOperations(t, err)
		f.awaitJob(t, queued.ID, func(j api.AsyncJob) bool { return j.Status == "succeeded" })
		id, err := domain.ParseRepoID(tc.repo)
		mustOperations(t, err)
		repo, err := f.db.GetRepository(f.ctx, id)
		mustOperations(t, err)
		_, body, err := f.kernel.GetAsset(f.ctx, repo, tc.path)
		mustOperations(t, err)
		raw, err := io.ReadAll(body)
		_ = body.Close()
		mustOperations(t, err)
		if !strings.Contains(string(raw), tc.expect) {
			t.Fatalf("indexed %s: %s", tc.path, raw)
		}
	}
	gc, err := f.auth.EnqueueJob(f.ctx, api.EnqueueJobRequest{Kind: "blob_gc", DryRun: true, Limit: 100})
	mustOperations(t, err)
	result := f.awaitJob(t, gc.ID, func(j api.AsyncJob) bool { return j.Status == "succeeded" })
	if !bytes.Contains(result.Result, []byte(`"dryRun":true`)) {
		t.Fatalf("GC result: %s", result.Result)
	}
}

func (f operationsFixture) awaitJob(t *testing.T, id string, done func(api.AsyncJob) bool) api.AsyncJob {
	t.Helper()
	deadline := time.Now().Add(12 * time.Second)
	for {
		job, err := f.auth.GetJob(f.ctx, id)
		mustOperations(t, err)
		if done(job) {
			return job
		}
		if time.Now().After(deadline) {
			t.Fatalf("job did not reach expected state: %+v", job)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (f operationsFixture) put(t *testing.T, repo, path string, data []byte, contentType string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(f.ctx, http.MethodPut, f.auth.BaseURL+"/repository/"+repo+"/"+path, bytes.NewReader(data))
	if err != nil {
		t.Error(err)
		return 0
	}
	req.Header.Set("Authorization", "Bearer "+f.auth.Token)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := f.auth.HTTPClient.Do(req)
	if err != nil {
		t.Error(err)
		return 0
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

func operationsGET[T any](t *testing.T, f operationsFixture, path string, want int) T {
	t.Helper()
	var value T
	req, err := http.NewRequestWithContext(f.ctx, http.MethodGet, f.auth.BaseURL+path, nil)
	mustOperations(t, err)
	req.Header.Set("Authorization", "Bearer "+f.auth.Token)
	resp, err := f.auth.HTTPClient.Do(req)
	mustOperations(t, err)
	defer resp.Body.Close()
	if resp.StatusCode != want {
		t.Fatalf("GET %s: %d, want %d", path, resp.StatusCode, want)
	}
	mustOperations(t, json.NewDecoder(resp.Body).Decode(&value))
	return value
}

func operationProblem(err error, status int, code string) bool {
	var problem *client.APIError
	return errors.As(err, &problem) && problem.Status == status && problem.Code == code && problem.RequestID != ""
}

func mustOperations(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
