package postgres

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/jackc/pgx/v5"
)

func blobTestDSN() string {
	if dsn := os.Getenv("ARKA_TEST_USAGE_DATABASE_URL"); dsn != "" {
		return dsn
	}
	return os.Getenv("ARKA_TEST_DATABASE_URL")
}

func usageFixture(t *testing.T) (*Store, domain.Repository, domain.Asset) {
	t.Helper()
	return usageFixtureForDSN(t, os.Getenv("ARKA_TEST_USAGE_DATABASE_URL"))
}

func usageFixtureForDSN(t *testing.T, dsn string) (*Store, domain.Repository, domain.Asset) {
	t.Helper()
	if dsn == "" {
		t.Skip("set ARKA_TEST_USAGE_DATABASE_URL or ARKA_TEST_DATABASE_URL to an isolated PostgreSQL database")
	}
	ctx := t.Context()
	s, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	if err = s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	id := domain.NewRepoID()
	p, err := s.CreatePool(ctx, domain.StoragePool{Name: id.String(), Driver: "fs"})
	if err != nil {
		t.Fatal(err)
	}
	repo, err := s.CreateRepository(ctx, domain.Repository{ID: id, PoolID: p.ID, Type: domain.RepoTypeHosted, Name: id.String(), Format: "fixture", Online: true, QuotaBytes: 80})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.UpsertBlob(ctx, domain.Blob{PoolID: p.ID, SHA256: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		if err := s.DeleteRepository(ctx, id); err != nil {
			t.Error(err)
		}
		if _, err := s.pool.Exec(ctx, "DELETE FROM blobs WHERE id=$1", b.ID); err != nil {
			t.Error(err)
		}
		if _, err := s.pool.Exec(ctx, "DELETE FROM storage_pools WHERE id=$1", p.ID); err != nil {
			t.Error(err)
		}
	})
	return s, repo, domain.Asset{RepoID: id, BlobID: b.ID, SizeBytes: 10}
}
func TestOverQuotaWriteReturnsProjectedUsageBeforeBlobValidation(t *testing.T) {
	s, repo, asset := usageFixture(t)
	ctx := t.Context()
	asset.Path = "existing"
	if _, err := s.UpsertAsset(ctx, asset); err != nil {
		t.Fatal(err)
	}
	asset.BlobID = domain.NewBlobID()
	for _, test := range []struct {
		path            string
		size, projected int64
	}{
		{"new", 75, 85},
		{"existing", 81, 81},
	} {
		asset.Path, asset.SizeBytes = test.path, test.size
		_, projected, err := s.UpsertAssetWithQuota(ctx, asset, repo.QuotaBytes)
		if !domain.IsCode(err, domain.ErrCodeQuotaExceeded) || projected != test.projected {
			t.Fatalf("%s: projected %d, error %v", test.path, projected, err)
		}
	}
}

func TestConcurrentRepositoryAccounting(t *testing.T) {
	s, repo, base := usageFixture(t)
	ctx := t.Context()
	check := func(wantCount, wantBytes int64) {
		t.Helper()
		var count, used, actualCount, actualBytes int64
		err := s.pool.QueryRow(ctx, `SELECT r.asset_count,r.used_bytes,count(a.id),coalesce(sum(a.size_bytes),0)
			FROM repositories r LEFT JOIN assets a ON a.repo_id=r.id WHERE r.id=$1 GROUP BY r.id`, repo.ID).Scan(&count, &used, &actualCount, &actualBytes)
		if err != nil || count != actualCount || used != actualBytes || wantCount >= 0 && count != wantCount || wantBytes >= 0 && used != wantBytes {
			t.Fatalf("stored=%d/%d actual=%d/%d expected=%d/%d: %v", count, used, actualCount, actualBytes, wantCount, wantBytes, err)
		}
	}
	var wg sync.WaitGroup
	var successes atomic.Int32
	for i := range 32 {
		wg.Go(func() {
			a := base
			a.Path = fmt.Sprintf("concurrent/%02d", i)
			_, projected, err := s.UpsertAssetWithQuota(ctx, a, 0)
			if err == nil {
				successes.Add(1)
				if projected > 80 {
					t.Errorf("successful write exceeded quota: %d", projected)
				}
			} else if !domain.IsCode(err, domain.ErrCodeQuotaExceeded) || projected != 90 {
				t.Errorf("unexpected rejected write: %d %v", projected, err)
			}
		})
	}
	wg.Wait()
	if successes.Load() != 8 {
		t.Fatalf("successful writes: %d", successes.Load())
	}
	check(8, 80)
	assets, err := s.ScanAssetsAfter(ctx, repo.ID, "", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 48 {
		wg.Go(func() {
			a := assets[i%len(assets)]
			switch i % 3 {
			case 0:
				a.SizeBytes = 9
				_, err := s.UpsertAsset(ctx, a)
				if err != nil && !domain.IsCode(err, domain.ErrCodeQuotaExceeded) {
					t.Error(err)
				}
			case 1:
				if _, err := s.DeleteAssetIfUnchanged(ctx, a); err != nil {
					t.Error(err)
				}
			case 2:
				if err := s.DeleteAssetByPath(ctx, repo.ID, a.Path); err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	check(-1, -1)
	// Roll back an entire successful DML statement, including its accounting triggers.
	sentinel := errors.New("rollback")
	before, bytes, err := s.RepositoryStats(ctx, repo.ID)
	if err != nil {
		t.Fatal(err)
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM assets WHERE repo_id=$1", repo.ID); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
	check(before, bytes)
	// Lowering quota must still permit deletion, and a stale snapshot must not delete a replacement.
	base.Path = "boundary"
	base.SizeBytes = 0
	saved, err := s.UpsertAsset(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	base.SizeBytes = 1
	replacement, err := s.UpsertAsset(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.DeleteAssetIfUnchanged(ctx, saved); ok || err != nil {
		t.Fatal(ok, err)
	}
	if _, err = s.pool.Exec(ctx, "UPDATE repositories SET quota_bytes=1 WHERE id=$1", repo.ID); err != nil {
		t.Fatal(err)
	}
	base.SizeBytes = 81
	if _, err = s.UpsertAsset(ctx, base); !domain.IsCode(err, domain.ErrCodeQuotaExceeded) {
		t.Fatal(err)
	}
	if ok, err := s.DeleteAssetIfUnchanged(ctx, replacement); !ok || err != nil {
		t.Fatal(ok, err)
	}
	check(before, bytes)
}

func TestImmutableConcurrentRelease(t *testing.T) {
	s, r, a := usageFixture(t)
	if r.WritePolicy != domain.WriteAllow {
		t.Fatal(r.WritePolicy)
	}
	r.WritePolicy = domain.WriteOnce
	stale := r
	var err error
	if r, err = s.UpdateRepository(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	stale.WritePolicy = domain.WriteAllow
	if _, err = s.UpdateRepository(t.Context(), stale); !domain.IsCode(err, domain.ErrCodeConflict) {
		t.Fatal("stale update replaced policy", err)
	}
	var wg sync.WaitGroup
	var accepted, conflicts atomic.Int32
	for i := range 16 {
		wg.Go(func() {
			candidate := a
			candidate.Path = "releases/pkg.jar"
			candidate.SHA256 = fmt.Sprint(i)
			_, _, err := s.WriteAsset(t.Context(), candidate, false)
			switch {
			case err == nil:
				accepted.Add(1)
			case domain.IsCode(err, domain.ErrCodeConflict):
				conflicts.Add(1)
			default:
				t.Error(err)
			}
		})
	}
	wg.Wait()
	count, used, err := s.RepositoryStats(t.Context(), r.ID)
	if accepted.Load() != 1 || conflicts.Load() != 15 || count != 1 || used != a.SizeBytes || err != nil {
		t.Fatal(accepted.Load(), conflicts.Load(), count, used, err)
	}
	winner, err := s.GetAssetByPath(t.Context(), r.ID, "releases/pkg.jar")
	if err != nil {
		t.Fatal(err)
	}
	retry, _, err := s.WriteAsset(t.Context(), winner, false)
	if err != nil || retry.UpdatedAt != winner.UpdatedAt {
		t.Fatal(retry, err)
	}
	a.Path = winner.Path
	if _, _, err = s.WriteAsset(t.Context(), a, true); err != nil {
		t.Fatal(err)
	}
	r.WritePolicy = domain.WriteDeny
	if _, err = s.UpdateRepository(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.WriteAsset(t.Context(), a, true); !domain.IsCode(err, domain.ErrCodeForbidden) {
		t.Fatal(err)
	}
}
