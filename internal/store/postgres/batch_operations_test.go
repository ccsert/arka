package postgres

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func TestLiveBatchImportRetentionAndDownloads(t *testing.T) {
	s, r, base := usageFixture(t)
	ctx := t.Context()
	if _, err := s.pool.Exec(ctx, "UPDATE repositories SET quota_bytes=0 WHERE id=$1", r.ID); err != nil {
		t.Fatal(err)
	}
	old := base
	old.Path = "batch/00"
	old.SizeBytes = 1
	before, err := s.UpsertAsset(ctx, old)
	if err != nil {
		t.Fatal(err)
	}
	batch := make([]*migrationWrite, 12)
	for i := range batch {
		a := base
		a.Path = fmt.Sprintf("batch/%02d", i)
		a.Origin = "migration"
		a.SHA512 = "digest"
		a.Uploader = "importer"
		batch[i] = &migrationWrite{ctx: ctx, asset: a}
	}
	if s.bulkMigrationWrites(batch) {
		t.Fatal("valid imports did not use the batch upsert")
	}
	for _, v := range batch {
		if v.err != nil || v.saved.ID.IsZero() || v.saved.Uploader != "importer" || v.saved.SHA512 != "digest" || v.saved.Path != v.asset.Path || v.bytes != 120 {
			t.Fatal(v.saved, v.bytes, v.err)
		}
	}
	id := batch[0].saved.ID
	if before.ID != id {
		t.Fatal("replacement changed identity")
	}
	var wg sync.WaitGroup
	for range 64 {
		wg.Go(func() {
			if err := s.RecordAssetDownload(ctx, id); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	got, err := s.GetAssetByPath(ctx, r.ID, old.Path)
	if err != nil || got.DownloadCount != 64 || got.LastDownloadedAt == nil {
		t.Fatal(got, err)
	}
	check := func(limit, offset int, allowed func(domain.RepoID, string) bool, wantPath string, wantTotal int64) {
		t.Helper()
		page, total, err := s.SearchAssetsPage(ctx, []domain.RepoID{r.ID}, spi.AssetSearchFilters{Query: "batch/"}, limit, offset, allowed)
		if err != nil || total != wantTotal || wantPath != "" && (len(page) != 1 || page[0].Asset.Path != wantPath) || wantPath == "" && len(page) != 0 {
			t.Fatal(page, total, err)
		}
	}
	check(1, 8, nil, "batch/08", 12)
	check(1, 12, nil, "", 12)
	check(1, 4, func(repo domain.RepoID, path string) bool { return repo == r.ID && path >= "batch/05" }, "batch/09", 7)
	check(1, 7, func(repo domain.RepoID, path string) bool { return path >= "batch/05" }, "", 7)
	stale := []domain.Asset{before, batch[1].saved, batch[2].saved}
	deleted, err := s.DeleteAssetsIfUnchanged(ctx, r.ID, stale)
	if err != nil || len(deleted) != 2 {
		t.Fatal(deleted, err)
	}
	if n, bytes, err := s.RepositoryStats(ctx, r.ID); err != nil || n != 10 || bytes != 100 {
		t.Fatal(n, bytes, err)
	}
}

func TestLiveAuditKeysetAndLiteralFilters(t *testing.T) {
	s, r, _ := usageFixture(t)
	ctx := t.Context()
	stamp := time.Now().UTC().Truncate(time.Microsecond)
	t.Cleanup(func() {
		if _, err := s.pool.Exec(context.Background(), "DELETE FROM audit_events WHERE actor=$1", r.Name); err != nil {
			t.Error(err)
		}
	})
	for _, action := range []string{"saved%_", "saved%_", "savedXY"} {
		if err := s.InsertAuditEvent(ctx, domain.AuditEvent{Actor: r.Name, Action: action, CreatedAt: stamp}); err != nil {
			t.Fatal(err)
		}
	}
	f := domain.AuditEventFilter{Actor: r.Name, Query: "%_", Limit: 1}
	first, total, err := s.QueryAuditEvents(ctx, f)
	if err != nil || total != 2 || len(first) != 1 {
		t.Fatal(first, total, err)
	}
	next, total, err := s.AuditEventsBefore(ctx, f, first[0].CreatedAt, first[0].ID)
	if err != nil || total != 2 || len(next) != 1 || next[0].ID == first[0].ID {
		t.Fatal(next, total, err)
	}
	last, total, err := s.AuditEventsBefore(ctx, f, next[0].CreatedAt, next[0].ID)
	if err != nil || total != 2 || len(last) != 0 {
		t.Fatal(last, total, err)
	}
}

func TestLiveQueueNotificationsCommitAndRetry(t *testing.T) {
	s, _, _ := usageFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	ready := make(chan struct{}, 8)
	stopped := make(chan error, 1)
	go func() {
		stopped <- s.ListenForJobs(ctx, func() {
			select {
			case ready <- struct{}{}:
			default:
			}
		})
	}()
	defer func() {
		cancel()
		select {
		case <-stopped:
		case <-time.After(3 * time.Second):
			t.Error("listener shutdown timed out")
		}
	}()
	wait := func() {
		t.Helper()
		select {
		case <-ready:
		case <-time.After(3 * time.Second):
			t.Fatal("missing job wakeup")
		}
	}
	wait()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	job, err := enqueueAsyncJob(ctx, tx, domain.AsyncJob{Kind: domain.JobKindBlobGC, RunAfter: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-ready:
		t.Fatal("listener woke before commit")
	case <-time.After(40 * time.Millisecond):
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	wait()
	t.Cleanup(func() {
		if _, err := s.pool.Exec(context.Background(), "DELETE FROM async_jobs WHERE id=$1", job.ID); err != nil {
			t.Error(err)
		}
	})
	if _, err := s.CancelAsyncJob(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RetryAsyncJob(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	wait()
	if d, err := s.NextJobDelay(ctx, time.Minute); err != nil || d > time.Second {
		t.Fatal(d, err)
	}
}

func TestLiveSearchUsesDirectorySnapshot(t *testing.T) {
	s, repo, a := usageFixture(t)
	ctx := t.Context()
	a.Path = "later"
	err := s.WithReadSnapshot(ctx, func(readCtx context.Context) error {
		// Establish the directory snapshot before a concurrent writer publishes.
		if _, err := s.GetRepository(readCtx, repo.ID); err != nil {
			return err
		}
		if _, err := s.UpsertAsset(ctx, a); err != nil {
			return err
		}
		found, total, err := s.SearchAssetsPage(readCtx, []domain.RepoID{repo.ID}, spi.AssetSearchFilters{}, 10, 0, nil)
		if len(found) != 0 || total != 0 {
			return fmt.Errorf("saw a later publication: %d/%d", len(found), total)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	found, total, err := s.SearchAssetsPage(ctx, []domain.RepoID{repo.ID}, spi.AssetSearchFilters{}, 10, 0, nil)
	if err != nil || len(found) != 1 || total != 1 {
		t.Fatal(found, total, err)
	}
}

func TestLiveRetentionCannotDeleteAfterNewDownload(t *testing.T) {
	s, r, base := usageFixture(t)
	ctx := t.Context()
	base.Path = "retention/idle-candidate"
	a, err := s.UpsertAsset(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RecordAssetDownload(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	ids, err := s.DeleteAssetsIfUnchanged(ctx, r.ID, []domain.Asset{a})
	if err != nil || len(ids) != 0 {
		t.Fatalf("stale candidate removed: %v %v", ids, err)
	}
	current, err := s.GetAssetByPath(ctx, r.ID, a.Path)
	if err != nil || current.LastDownloadedAt == nil {
		t.Fatalf("asset activity lost: %v %v", current.LastDownloadedAt, err)
	}
}
