package postgres

import (
	"context"
	"github.com/ccsert/arka/internal/domain"
	"testing"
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
}
