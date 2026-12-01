package postgres

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/retention"
	"github.com/ccsert/arka/internal/spi"
)

type inventoryTestMetadata struct {
	*Store
	pool domain.PoolID
}

func (m inventoryTestMetadata) ListPools(context.Context) ([]domain.StoragePool, error) {
	return []domain.StoragePool{{ID: m.pool}}, nil
}

type inventoryTestClock struct {
	spi.BlobStore
	advance time.Duration
}

func (s *inventoryTestClock) WalkGenerationObjects(ctx context.Context, before time.Time, visit func(spi.GenerationObject) error) error {
	return s.BlobStore.(spi.GenerationObjectInventory).WalkGenerationObjects(ctx, before.Add(s.advance), visit)
}

func TestLiveBlobGCSweepsLateGeneration(t *testing.T) {
	withLiveBlobBackends(t, func(t *testing.T, backend spi.BlobStore) {
		s, repo, fixture := usageFixtureForDSN(t, blobTestDSN())
		cleanupBlobTestRows(t, s, repo)
		ctx := t.Context()
		if _, err := s.pool.Exec(ctx, "DELETE FROM blobs WHERE id=$1", fixture.BlobID); err != nil {
			t.Fatal(err)
		}
		const digest = "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"
		late := domain.Blob{ID: domain.NewBlobID(), PoolID: repo.PoolID, SHA256: digest, StorageKey: digest + "11223344556677889900aabbccddeeff"}
		if _, err := s.PrepareBlobWrite(ctx, late, nil); err != nil {
			t.Fatal(err)
		}
		// Pause a PUT already in progress before its final storage mutation.
		sent, land := make(chan struct{}), make(chan struct{})
		finish := make(chan error, 1)
		release := sync.OnceFunc(func() { close(land) })
		t.Cleanup(release)
		go func() {
			_, err := backend.(spi.KeyedBlobStore).PutWithKey(ctx, strings.NewReader("late bytes"), func(spi.BlobDigest) (string, error) {
				close(sent)
				select {
				case <-land:
					return late.StorageKey, nil
				case <-ctx.Done():
					return "", ctx.Err()
				}
			})
			finish <- err
		}()
		select {
		case <-sent:
		case err := <-finish:
			t.Fatalf("late PUT failed before dispatch: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		if _, err := s.pool.Exec(ctx, "UPDATE pending_blob_deletes SET lease_expires_at=now()-interval '2 minutes',retry_after=now() WHERE id=$1", late.ID); err != nil {
			t.Fatal(err)
		}
		if deleted, err := s.CollectBlob(ctx, late, backend.Delete); !deleted || err != nil {
			t.Fatalf("clear intent before PUT lands: %t %v", deleted, err)
		}

		putKey := func(key string) {
			t.Helper()
			_, err := backend.(spi.KeyedBlobStore).PutWithKey(ctx, strings.NewReader("late bytes"), func(spi.BlobDigest) (string, error) { return key, nil })
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := backend.Delete(context.Background(), key); err != nil {
					t.Error(err)
				}
			})
		}
		release()
		if err := <-finish; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := backend.Delete(context.Background(), late.StorageKey); err != nil {
				t.Error(err)
			}
		})
		legacy, err := backend.Put(ctx, strings.NewReader("legacy namespace"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = backend.Delete(context.Background(), legacy.SHA256) })

		// A second pool can point to the same root/bucket. Neither an in-flight
		// intent nor a live generation in that pool can be swept by this inventory.
		owner, otherRepo, otherFixture := usageFixtureForDSN(t, blobTestDSN())
		cleanupBlobTestRows(t, owner, otherRepo)
		if _, err := owner.pool.Exec(ctx, "DELETE FROM blobs WHERE id=$1", otherFixture.BlobID); err != nil {
			t.Fatal(err)
		}
		active := domain.Blob{ID: domain.NewBlobID(), PoolID: otherRepo.PoolID, SHA256: digest, StorageKey: digest + "aabbccddeeff11223344556677889900"}
		if _, err := owner.PrepareBlobWrite(ctx, active, nil); err != nil {
			t.Fatal(err)
		}
		putKey(active.StorageKey)
		live := domain.Blob{ID: domain.NewBlobID(), PoolID: otherRepo.PoolID, SHA256: strings.Repeat("a", 64), StorageKey: strings.Repeat("a", 96)}
		if _, err := owner.PrepareBlobWrite(ctx, live, nil); err != nil {
			t.Fatal(err)
		}
		putKey(live.StorageKey)
		if _, err := owner.CommitBlobWrite(ctx, live, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := owner.UpsertAsset(ctx, domain.Asset{RepoID: otherRepo.ID, BlobID: live.ID, Path: "referenced"}); err != nil {
			t.Fatal(err)
		}

		clock := &inventoryTestClock{BlobStore: backend}
		registry := spi.NewBlobStoreRegistry()
		registry.MustRegister("fs", func(context.Context, json.RawMessage) (spi.BlobStore, error) { return clock, nil })
		k := newBlobTestKernel(t, core.KernelOptions{Store: s, DefaultPoolID: repo.PoolID, DefaultBlobStore: clock, BlobStores: registry})
		svc := retention.NewService(s, s, inventoryTestMetadata{s, repo.PoolID}, k.ResolveBlobStore, nil)
		actor := domain.Principal{UserID: domain.NewUserID(), Role: domain.RoleAdmin, Authenticated: true}
		run := func(ctx context.Context, dry bool, wantFound, wantDeleted int64) {
			t.Helper()
			res, err := svc.RunBlobGC(ctx, actor, dry, 20)
			if err != nil || res.OrphanedBlobs != wantFound || res.DeletedBlobs != wantDeleted {
				t.Fatalf("GC dry=%t: %+v err=%v", dry, res, err)
			}
		}
		run(ctx, false, 0, 0)
		// Move the inventory clock past the grace period without waiting an hour.
		clock.advance = 2 * time.Hour
		run(spi.WithPendingBlobGC(ctx), false, 0, 0)
		run(ctx, true, 1, 0)
		if exists, err := backend.Exists(ctx, late.StorageKey); !exists || err != nil {
			t.Fatalf("dry run changed storage: %t %v", exists, err)
		}
		run(ctx, false, 1, 1)
		for _, key := range []string{legacy.SHA256, live.StorageKey, active.StorageKey} {
			if exists, err := backend.Exists(ctx, key); !exists || err != nil {
				t.Fatalf("protected object %s: %t %v", key, exists, err)
			}
		}
		if exists, err := backend.Exists(ctx, late.StorageKey); exists || err != nil {
			t.Fatalf("late object survived: %t %v", exists, err)
		}
	})
}
