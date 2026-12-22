package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/ccsert/arka/internal/domain"
)

func TestLivePoolUsageSharedAndOrphan(t *testing.T) {
	s, r, _ := usageFixture(t)
	ctx := t.Context()
	id := domain.NewRepoID()
	b, err := s.CreateRepository(ctx, domain.Repository{ID: id, Name: id.String(), Type: domain.RepoTypeHosted, Format: r.Format, PoolID: r.PoolID, Online: true})
	if err != nil {
		t.Fatal(err)
	}
	shared, err := s.UpsertBlob(ctx, domain.Blob{PoolID: r.PoolID, SHA256: "shared", SizeBytes: 11})
	if err != nil {
		t.Fatal(err)
	}
	orphan, err := s.UpsertBlob(ctx, domain.Blob{PoolID: r.PoolID, SHA256: "orphan", SizeBytes: 7})
	if err != nil {
		t.Fatal(err)
	}
	for _, repo := range []domain.Repository{r, b} {
		if _, err := s.UpsertAsset(ctx, domain.Asset{RepoID: repo.ID, BlobID: shared.ID, SizeBytes: 11, Path: "shared", SHA256: "shared"}); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		ctx := context.Background()
		if err := s.DeleteRepository(ctx, b.ID); err != nil {
			t.Error(err)
		}
		if err := s.DeleteAssetByPath(ctx, r.ID, "shared"); err != nil {
			t.Error(err)
		}
		if _, err := s.pool.Exec(ctx, "DELETE FROM blobs WHERE id=$1 OR id=$2", shared.ID, orphan.ID); err != nil {
			t.Error(err)
		}
	})
	v, err := s.PoolUsageDetail(ctx, r.PoolID)
	if err != nil {
		t.Fatal(err)
	}
	// The fixture also owns an empty, unreferenced blob.
	if v.PhysicalBytes != 18 || v.BlobCount != 3 || v.ReclaimableBytes != 7 || v.ReclaimableBlobCount != 2 || len(v.Repositories) != 2 || v.MeasuredAt.IsZero() {
		t.Fatal(v)
	}
	for _, row := range v.Repositories {
		if row.AssetCount != 1 || row.UsedBytes != 11 {
			t.Fatal(row)
		}
	}

	if v.ActiveBytes != 11 || v.ActiveBlobs != 1 || v.LogicalBytes != 22 || v.HeldBytes != 0 || v.PendingBlobs != 0 || len(v.History) != 1 || v.History[0].SampledAt == nil {
		t.Fatal(v)
	}
	// An observation gap must stay distinguishable from an empty pool.
	_, err = s.pool.Exec(ctx, `INSERT INTO storage_pool_daily(pool_id,day,sampled_at,registered_bytes,collected_bytes)
 VALUES($1,(now() AT TIME ZONE 'UTC')::date-30,now()-interval '30 days',99,0),
 ($1,(now() AT TIME ZONE 'UTC')::date-29,now()-interval '29 days',17,0),
 ($1,(now() AT TIME ZONE 'UTC')::date-2,NULL,0,5)`, r.PoolID)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.SampleStorageUsage(ctx); err != nil {
			t.Fatal(err)
		}
	}
	v, err = s.PoolUsageDetail(ctx, r.PoolID)
	if err != nil || len(v.History) != 3 || v.History[0].RegisteredBytes != 17 || v.History[1].SampledAt != nil || v.History[1].CollectedBytes != 5 || v.History[2].LogicalBytes != 22 || v.History[2].RegisteredBytes != 18 {
		t.Fatal(v, err)
	}
	var snapshots int
	if err := s.pool.QueryRow(ctx, "SELECT count(*) FROM storage_pool_daily WHERE pool_id=$1", r.PoolID).Scan(&snapshots); err != nil || snapshots != 3 {
		t.Fatal(snapshots, err)
	}
}

func TestLivePoolUsageFinalizedGC(t *testing.T) {
	s, repo, _ := usageFixture(t)
	ctx := t.Context()
	orphan, err := s.UpsertBlob(ctx, domain.Blob{PoolID: repo.PoolID, SHA256: "remove-me", SizeBytes: 37})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = s.pool.Exec(context.Background(), "DELETE FROM pending_blob_deletes WHERE id=$1", orphan.ID)
		_, _ = s.pool.Exec(context.Background(), "DELETE FROM blobs WHERE id=$1", orphan.ID)
	})
	failed := errors.New("transient backend failure")
	deleted, err := s.CollectBlob(ctx, orphan, func(context.Context, string) error { return failed })
	if !errors.Is(err, failed) || deleted {
		t.Fatal(deleted, err)
	}
	check := func(pending, collected int64) {
		t.Helper()
		v, err := s.PoolUsageDetail(ctx, repo.PoolID)
		if err != nil || v.PendingBytes != pending*37 || v.PendingBlobs != pending || v.RetryBlobs != pending || v.History[len(v.History)-1].CollectedBytes != collected*37 || v.History[len(v.History)-1].CollectedBlobs != collected {
			t.Fatal(v, err)
		}
	}
	check(1, 0)
	makeBlobDue(t, s, orphan.ID)
	for i := range 2 {
		deleted, err = s.CollectBlob(ctx, orphan, func(context.Context, string) error { return nil })
		if err != nil || deleted != (i == 0) {
			t.Fatal(deleted, err)
		}
		if err := s.SampleStorageUsage(ctx); err != nil {
			t.Fatal(err)
		}
		check(0, 1)
	}
}
