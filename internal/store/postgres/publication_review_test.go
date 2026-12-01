package postgres

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/formats/pub"
	"github.com/ccsert/arka/internal/jobs"
	"github.com/ccsert/arka/internal/spi"
	storagefs "github.com/ccsert/arka/internal/storage/fs"
	"github.com/jackc/pgx/v5"
)

func TestLiveAdvisoryPublicationKeepsSessionOnRollback(t *testing.T) {
	s, repo, _ := publicationFixture(t, "raw")
	ctx := t.Context()
	observer, err := pgx.ConnectConfig(ctx, s.pool.Config().ConnConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer observer.Close(context.Background())
	key := "review:" + repo.ID.String()
	assertLock := func(wantFree bool) {
		t.Helper()
		var acquired bool
		if err := observer.QueryRow(ctx, "SELECT pg_try_advisory_lock(hashtextextended($1,0))", key).Scan(&acquired); err != nil || acquired != wantFree {
			t.Fatalf("observer acquired=%v, want %v, error=%v", acquired, wantFree, err)
		}
		if acquired {
			if _, err := observer.Exec(ctx, "SELECT pg_advisory_unlock(hashtextextended($1,0))", key); err != nil {
				t.Fatal(err)
			}
		}
	}

	writeErr := errors.New("rollback")
	ok, err := s.TryWithAdvisoryLock(ctx, key, func(outer context.Context) error {
		if err := s.WithPublication(outer, repo.ID, func(context.Context) error { return writeErr }); !errors.Is(err, writeErr) {
			t.Fatalf("ordinary rollback: %v", err)
		}
		assertLock(false)
		func() {
			defer func() {
				if recover() != writeErr {
					t.Error("publication did not propagate panic")
				}
			}()
			_ = s.WithPublication(outer, repo.ID, func(context.Context) error { panic(writeErr) })
		}()
		assertLock(false)
		child, cancel := context.WithCancel(outer)
		defer cancel()
		if err := s.WithPublication(child, repo.ID, func(context.Context) error {
			cancel()
			return nil
		}); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled publication: %v", err)
		}
		assertLock(false)
		return s.WithPublication(outer, repo.ID, func(context.Context) error { return nil })
	})
	if !ok || err != nil {
		t.Fatalf("outer lock: %v, %v", ok, err)
	}
	assertLock(true)

	ok, err = s.TryWithAdvisoryLock(ctx, key, func(outer context.Context) error {
		err := s.WithPublication(outer, repo.ID, func(txCtx context.Context) error {
			return txCtx.Value(publicationKey{}).(publication).tx.Conn().Close(ctx)
		})
		if !errors.Is(err, errAdvisorySessionLost) || !errors.Is(context.Cause(outer), errAdvisorySessionLost) {
			t.Fatalf("loss did not cancel owner: inner=%v, outer=%v", err, context.Cause(outer))
		}
		if err := s.WithPublication(context.WithoutCancel(outer), repo.ID, func(context.Context) error {
			t.Error("lost publication session was reused")
			return nil
		}); !errors.Is(err, errAdvisorySessionLost) {
			t.Errorf("expected subsequent publication to fail: %v", err)
		}
		return nil
	})
	if !ok || !errors.Is(err, errAdvisorySessionLost) {
		t.Fatalf("outer lock swallowed loss: %v, %v", ok, err)
	}
	// Closing the socket fences writes immediately. PostgreSQL releases the
	// lock as its backend processes the disconnect.
	release, finish := context.WithTimeout(ctx, 2*time.Second)
	defer finish()
	if _, err := observer.Exec(release, "SELECT pg_advisory_lock(hashtextextended($1,0))", key); err != nil {
		t.Fatalf("lost session did not release its server lock: %v", err)
	}
}

type workerPubOperations struct {
	jobs.RepositoryOperations
	importArchive func(context.Context) error
}

func (o workerPubOperations) ExecuteMigrationJobByID(ctx context.Context, _ domain.MigrationJobID, _ string) error {
	return o.importArchive(ctx)
}

type pausedArchiveWrite struct {
	*storagefs.Store
	entered, resume chan struct{}
	once            sync.Once
}

func (b *pausedArchiveWrite) PutWithKey(ctx context.Context, body io.Reader, key func(spi.BlobDigest) (string, error)) (spi.BlobDigest, error) {
	b.once.Do(func() {
		close(b.entered)
		select {
		case <-b.resume:
		case <-ctx.Done():
		}
	})
	return b.Store.PutWithKey(ctx, body, key)
}

type pausedPubCatalog struct {
	*core.Kernel
	locked, resume chan struct{}
}

func (k *pausedPubCatalog) WithRepositoryAssetLock(ctx context.Context, repo domain.RepoID, path string, write func(context.Context) error) error {
	return k.Kernel.WithRepositoryAssetLock(ctx, repo, path, func(ctx context.Context) error {
		close(k.locked)
		select {
		case <-k.resume:
			return write(ctx)
		case <-ctx.Done():
			return ctx.Err()
		}
	})
}

func TestLiveSmallPoolWorkerPubPublishConcurrentDeleteAndHeartbeat(t *testing.T) {
	s, repo, _ := publicationFixture(t, "pub")
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	fs, err := storagefs.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	driver := pub.New()
	seed := publicationKernel(t, s, repo, fs, driver)
	if _, err := seed.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: "delete-me", Body: strings.NewReader("delete")}); err != nil {
		t.Fatal(err)
	}
	blobs := &pausedArchiveWrite{Store: fs, entered: make(chan struct{}), resume: make(chan struct{})}
	rt := &pausedPubCatalog{Kernel: publicationKernel(t, s, repo, blobs, driver), locked: make(chan struct{}), resume: make(chan struct{})}
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	const spec = "name: worker_demo\nversion: 1.0.0\n"
	if err := tw.WriteHeader(&tar.Header{Name: "pubspec.yaml", Mode: 0o600, Size: int64(len(spec))}); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(tw, spec); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	const path = "packages/worker_demo/versions/1.0.0.tar.gz"
	jobID := domain.NewMigrationJobID()
	rawJob, err := json.Marshal(spi.MigrationJobPayload{MigrationJobID: jobID})
	if err != nil {
		t.Fatal(err)
	}
	job, err := s.EnqueueAsyncJob(ctx, domain.AsyncJob{Kind: domain.JobKindMigrationSync, Payload: rawJob, CreatedBy: "publisher"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = s.pool.Exec(context.Background(), "DELETE FROM async_jobs WHERE id=$1", job.ID) })
	reader, err := pgx.ConnectConfig(ctx, s.pool.Config().ConnConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close(context.Background())

	worker := jobs.NewWorker(jobs.Options{
		Store: s, LeaseTTL: 3 * time.Second, Repositories: workerPubOperations{importArchive: func(ctx context.Context) error {
			_, err := driver.ImportAsset(auth.WithAssetOrigin(ctx, "migration"), rt, repo, path, "", bytes.NewReader(archive.Bytes()), "")
			return err
		}},
	})
	worker.Start()
	defer func() {
		shutdown, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if err := worker.Shutdown(shutdown); err != nil {
			t.Error(err)
		}
	}()
	await := func(signal <-chan struct{}) {
		t.Helper()
		select {
		case <-signal:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	poll := func(check func() bool) {
		t.Helper()
		for !check() {
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	await(blobs.entered)
	var initial time.Time
	if err := reader.QueryRow(ctx, "SELECT lease_until FROM async_jobs WHERE id=$1 AND status='running'", job.ID).Scan(&initial); err != nil {
		t.Fatal(err)
	}
	poll(func() bool {
		var lease time.Time
		err := reader.QueryRow(ctx, "SELECT lease_until FROM async_jobs WHERE id=$1 AND status='running'", job.ID).Scan(&lease)
		return err == nil && lease.After(initial)
	})
	close(blobs.resume)
	await(rt.locked)

	deleted := make(chan error, 1)
	var deletes sync.WaitGroup
	deletes.Go(func() { deleted <- s.DeleteAssetByPath(ctx, repo.ID, "delete-me") })
	defer func() { cancel(); deletes.Wait() }()
	poll(func() bool {
		var waiting bool
		err := reader.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type='Lock' AND query LIKE 'SELECT quota_bytes,%FOR NO KEY UPDATE')`).Scan(&waiting)
		return err == nil && waiting
	})
	close(rt.resume)
	select {
	case err := <-deleted:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	poll(func() bool {
		got, err := s.GetAsyncJob(ctx, job.ID)
		if err == nil && got.Status == domain.JobStatusQueued {
			t.Fatalf("job requeued: %s", got.LastError)
		}
		return err == nil && got.Status == domain.JobStatusSucceeded && got.Attempts == 1
	})
	for _, asset := range []string{path, path + ".json"} {
		if _, err := s.GetAssetByPath(ctx, repo.ID, asset); err != nil {
			t.Fatal(err)
		}
	}
}

// Delay after the real outbox write, with the upload and its final asset still
// in one PostgreSQL transaction.
type expireAfterOutbox struct {
	*Store
	upload domain.UploadID
	wrote  bool
}

func (s *expireAfterOutbox) EnqueuePublicationEvent(ctx context.Context, ev spi.Event) error {
	if err := s.Store.EnqueuePublicationEvent(ctx, ev); err != nil {
		return err
	}
	s.wrote = true
	p := ctx.Value(publicationKey{}).(publication)
	_, err := p.tx.Exec(ctx, "SELECT pg_sleep_until(expires_at + interval '1 millisecond') FROM upload_sessions WHERE id=$1", s.upload)
	return err
}

func TestLiveUploadExpiryRollsBackAssetAndOutbox(t *testing.T) {
	s, repo, _ := publicationFixture(t, "oci")
	ctx := t.Context()
	bs, err := storagefs.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	session, err := s.CreateUpload(ctx, repo, "project")
	if err != nil {
		t.Fatal(err)
	}
	wrapped := &expireAfterOutbox{Store: s, upload: session.ID}
	kernel := core.NewKernel(core.KernelOptions{
		Store: wrapped, DefaultPoolID: repo.PoolID, DefaultBlobStore: bs,
	})
	defer kernel.Shutdown(context.Background())
	hook, err := s.CreateWebhook(ctx, domain.Webhook{
		Name: repo.Name, URL: "https://example.invalid", Enabled: true, Events: []string{"asset.published"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.DeleteWebhook(ctx, hook.ID)
	if _, err := s.pool.Exec(ctx, "UPDATE upload_sessions SET expires_at=clock_timestamp()+interval '1 second' WHERE id=$1", session.ID); err != nil {
		t.Fatal(err)
	}
	const digest = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"
	path := "blobs/" + digest
	_, err = kernel.WriteUpload(ctx, repo, "project", session.ID, 0, 5, strings.NewReader("hello"), path, digest)
	if !wrapped.wrote || !domain.IsCode(err, domain.ErrCodeNotFound) {
		t.Fatalf("expired finalization after outbox insert=%v: %v", wrapped.wrote, err)
	}
	if _, err := s.GetAssetByPath(ctx, repo.ID, path); !domain.IsCode(err, domain.ErrCodeNotFound) {
		t.Fatalf("asset from expired session committed: %v", err)
	}
	var queued int
	if err := s.pool.QueryRow(ctx, "SELECT count(*) FROM async_jobs WHERE payload->>'webhookId'=$1", hook.ID.String()).Scan(&queued); err != nil || queued != 0 {
		t.Fatalf("expired session committed %d delivery jobs: %v", queued, err)
	}
}
