package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/internal/storage/fs"
	"github.com/ccsert/arka/internal/storage/s3"
	"github.com/jackc/pgx/v5"
)

func TestLiveBlobCollectionAndPublication(t *testing.T) {
	s, repo, asset := usageFixtureForDSN(t, blobTestDSN())
	peer, otherRepo, otherAsset := usageFixtureForDSN(t, blobTestDSN())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	blob := domain.Blob{ID: asset.BlobID, PoolID: repo.PoolID, SHA256: "fixture"}
	var calls int
	remove := func(context.Context, string) error {
		calls++
		return nil
	}

	deleted, err := s.CollectBlob(ctx, blob, nil, func(ctx context.Context, _ string) error {
		// Pause GC after its physical delete. The same digest can have just been
		// written to storage. The publisher must leave a retryable deletion.
		if _, err := s.UpsertBlob(ctx, domain.Blob{PoolID: blob.PoolID, SHA256: blob.SHA256}); !domain.IsCode(err, domain.ErrCodeConflict) {
			t.Errorf("same digest while GC owns it: %v", err)
		}
		if other, err := peer.UpsertBlob(ctx, domain.Blob{PoolID: otherRepo.PoolID, SHA256: blob.SHA256}); err != nil || other.ID != otherAsset.BlobID {
			t.Errorf("same digest in another pool should stay independent: blob=%+v err=%v", other, err)
		}
		// A stale GC listing cannot start a second Delete.
		if collected, err := peer.CollectBlob(ctx, blob, nil, remove); collected || err != nil {
			t.Errorf("competing collector: collected=%t err=%v", collected, err)
		}
		// A publisher that obtained the old blob ID must not be able to publish.
		asset.Path = "racing"
		if _, err := s.UpsertAsset(ctx, asset); !domain.IsCode(err, domain.ErrCodeConflict) {
			t.Errorf("stale blob ID with no physical object: %v", err)
		}
		return nil
	})
	if deleted || err != nil || calls != 0 {
		t.Fatalf("overlap should defer confirmation: deleted=%t calls=%d err=%v", deleted, calls, err)
	}
	assertBlobCandidate(t, s, blob.ID, true)

	if deleted, err = s.CollectBlob(ctx, blob, nil, remove); !deleted || err != nil || calls != 1 {
		t.Fatalf("retry: deleted=%t calls=%d err=%v", deleted, calls, err)
	}
	replacement, err := s.UpsertBlob(ctx, domain.Blob{PoolID: blob.PoolID, SHA256: blob.SHA256})
	if err != nil || replacement.ID == blob.ID {
		t.Fatalf("register replacement: %+v, %v", replacement, err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		if _, err := s.pool.Exec(ctx, "DELETE FROM assets WHERE blob_id = $1", replacement.ID); err != nil {
			t.Error(err)
		}
		if _, err := s.pool.Exec(ctx, "DELETE FROM blobs WHERE id = $1", replacement.ID); err != nil {
			t.Error(err)
		}
	})
	asset.BlobID, asset.Path = replacement.ID, "replacement"
	if err := s.WithAssetWrite(ctx, repo.ID, func(ctx context.Context) error {
		if _, err := s.UpsertAsset(ctx, asset); err != nil {
			return err
		}
		// The asset FK holds a key-share lock until publication commits.
		// GC should skip the candidate without waiting on the repository.
		if collected, err := peer.CollectBlob(ctx, replacement, nil, remove); collected || err != nil {
			t.Errorf("collector during asset commit: collected=%t err=%v", collected, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, candidate := range []domain.Blob{blob, replacement} {
		if deleted, err = s.CollectBlob(ctx, candidate, nil, remove); deleted || err != nil || calls != 1 {
			t.Fatalf("referenced replacement: deleted=%t calls=%d err=%v", deleted, calls, err)
		}
	}
}

func TestLiveBlobCollectionRecoversPendingDeletion(t *testing.T) {
	s, repo, asset := usageFixtureForDSN(t, blobTestDSN())
	ctx := t.Context()
	blob := domain.Blob{ID: asset.BlobID, PoolID: repo.PoolID, SHA256: "fixture"}

	unavailable := errors.New("object store unavailable")
	if deleted, err := s.CollectBlob(ctx, blob, nil, func(context.Context, string) error {
		return unavailable
	}); deleted || !errors.Is(err, unavailable) {
		t.Fatalf("physical deletion failure: deleted=%t err=%v", deleted, err)
	}
	assertBlobCandidate(t, s, blob.ID, false)
	var count int
	var reason string
	if err := s.pool.QueryRow(ctx, "SELECT attempt_count,last_error FROM pending_blob_deletes WHERE id=$1 AND retry_after>now()", blob.ID).Scan(&count, &reason); err != nil || count != 1 || reason == "" {
		t.Fatalf("retry backoff: %d %q %v", count, reason, err)
	}
	makeBlobDue(t, s, blob.ID)

	// Stop a collector after its claim commits without finalizing the deletion.
	collector, err := pgx.Connect(ctx, blobTestDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer collector.Close(context.Background())
	if key, _, err := claimBlobDeletion(ctx, collector, blob); key == "" || err != nil {
		t.Fatalf("claim pending retry: key=%q err=%v", key, err)
	}
	assertBlobCandidate(t, s, blob.ID, false)
	var stopped bool
	if err := s.pool.QueryRow(ctx, "SELECT pg_terminate_backend($1, 3000)", collector.PgConn().PID()).Scan(&stopped); err != nil || !stopped {
		t.Fatalf("terminate collector: stopped=%t err=%v", stopped, err)
	}
	assertBlobCandidate(t, s, blob.ID, true)

	if deleted, err := s.CollectBlob(ctx, blob, nil, func(context.Context, string) error { return nil }); !deleted || err != nil {
		t.Fatalf("resume pending deletion from the dead session: deleted=%t err=%v", deleted, err)
	}
	assertBlobCandidate(t, s, blob.ID, false)
}

func assertBlobCandidate(t *testing.T, s *Store, id domain.BlobID, want bool) {
	t.Helper()
	candidates, err := s.ListUnreferencedBlobs(t.Context(), 2000)
	if err != nil {
		t.Fatal(err)
	}
	if found := slices.ContainsFunc(candidates, func(blob domain.Blob) bool { return blob.ID == id }); found != want {
		t.Fatalf("blob GC candidate %s: got %t, want %t", id, found, want)
	}
}

func TestLiveBlobZombieDelete(t *testing.T) {
	t.Run("FS", func(t *testing.T) {
		backend, err := fs.New(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		testBlobZombieDelete(t, backend)
	})
	t.Run("RustFS", func(t *testing.T) {
		endpoint := os.Getenv("ARKA_TEST_S3_ENDPOINT")
		if endpoint == "" {
			t.Skip("set ARKA_TEST_S3_ENDPOINT for the live RustFS case")
		}
		config := s3.Config{Endpoint: endpoint, Region: "us-east-1", Bucket: "arka-gc-" + domain.NewBlobID().String(), PathStyle: true,
			AccessKey: os.Getenv("ARKA_TEST_S3_ACCESS_KEY"), SecretKey: os.Getenv("ARKA_TEST_S3_SECRET_KEY")}
		backend, err := s3.New(config)
		if err != nil {
			t.Fatal(err)
		}
		if err := backend.EnsureBucket(t.Context()); err != nil {
			t.Fatal(err)
		}
		testBlobZombieDelete(t, backend)
	})
}

func testBlobZombieDelete(t *testing.T, backend spi.BlobStore) {
	s, repo, _ := usageFixtureForDSN(t, blobTestDSN())
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	const payload = "same digest after collector takeover"
	digest, err := backend.Put(ctx, strings.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	old, err := s.UpsertBlob(ctx, domain.Blob{PoolID: repo.PoolID, SHA256: digest.SHA256, SizeBytes: digest.SizeBytes})
	if err != nil {
		t.Fatal(err)
	}
	registry := spi.NewBlobStoreRegistry()
	registry.MustRegister("fs", func(context.Context, json.RawMessage) (spi.BlobStore, error) { return backend, nil })
	k := newBlobTestKernel(t, core.KernelOptions{Store: s, DefaultPoolID: repo.PoolID, DefaultBlobStore: backend, BlobStores: registry})
	put := func(path string) domain.Asset {
		asset, err := k.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: path, Body: strings.NewReader(payload)})
		if err != nil {
			t.Fatal(err)
		}
		return asset
	}
	read := func(path string) {
		_, content, err := k.GetAsset(ctx, repo, path)
		if err != nil {
			t.Fatalf("download %s: %v", path, err)
		}
		defer content.Close()
		data, err := io.ReadAll(content)
		if err != nil || string(data) != payload {
			t.Fatalf("download %s: %q %v", path, data, err)
		}
	}
	legacy := put("legacy")
	if legacy.BlobID != old.ID || legacy.ObjectKey() != digest.SHA256 {
		t.Fatalf("legacy address changed: %+v", legacy)
	}
	read(legacy.Path)
	if err := k.DeleteAsset(ctx, repo, legacy.Path); err != nil {
		t.Fatal(err)
	}

	var replacement domain.Asset
	deleted, err := s.CollectBlob(ctx, old, backend.Exists, func(ctx context.Context, oldKey string) error {
		// G1 is paused at the storage boundary while G2 takes over and W publishes.
		var stopped bool
		err := s.pool.QueryRow(ctx, `SELECT pg_terminate_backend(owner_pid,3000)
      FROM pending_blob_deletes WHERE id=$1`, old.ID).Scan(&stopped)
		if err != nil || !stopped {
			t.Fatalf("terminate first collector: %t %v", stopped, err)
		}
		if ok, err := s.CollectBlob(ctx, old, backend.Exists, backend.Delete); !ok || err != nil {
			t.Fatalf("takeover: %t %v", ok, err)
		}
		replacement = put("published")
		if replacement.ObjectKey() == oldKey {
			t.Fatalf("replacement reused old key %q", oldKey)
		}
		t.Cleanup(func() {
			ctx := context.Background()
			if err := backend.Delete(ctx, replacement.ObjectKey()); err != nil {
				t.Error(err)
			}
			if _, err := s.pool.Exec(ctx, "DELETE FROM assets WHERE blob_id=$1", replacement.BlobID); err != nil {
				t.Error(err)
			}
			if _, err := s.pool.Exec(ctx, "DELETE FROM blobs WHERE id=$1", replacement.BlobID); err != nil {
				t.Error(err)
			}
		})
		second := put("deduplicated")
		if second.BlobID != replacement.BlobID {
			t.Fatalf("same digest did not deduplicate")
		}
		return backend.Delete(ctx, oldKey)
	})
	if deleted || err == nil {
		t.Fatalf("old collector finalization should fail: %t %v", deleted, err)
	}
	read(replacement.Path)
	read("deduplicated")
}

type failingBlobCommit struct{ *Store }

func (failingBlobCommit) CommitBlobWrite(context.Context, domain.Blob) (domain.Blob, error) {
	return domain.Blob{}, context.Canceled
}

func TestLiveBlobWriteSurvivesUncommittedRegistration(t *testing.T) {
	s, repo, _ := usageFixtureForDSN(t, blobTestDSN())
	ctx := t.Context()
	backend, err := fs.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	k := newBlobTestKernel(t, core.KernelOptions{Store: failingBlobCommit{s}, DefaultPoolID: repo.PoolID, DefaultBlobStore: backend})
	_, err = k.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: "cancelled", Body: strings.NewReader("unregistered blob")})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("registration error: %v", err)
	}
	var b domain.Blob
	if err := s.pool.QueryRow(ctx, `SELECT id,sha256,storage_key FROM pending_blob_deletes
  WHERE pool_id=$1 AND NOT write_unconfirmed AND retry_after<=now()`, repo.PoolID).Scan(&b.ID, &b.SHA256, &b.StorageKey); err != nil {
		t.Fatal(err)
	}
	b.PoolID = repo.PoolID
	if exists, err := backend.Exists(ctx, b.StorageKey); !exists || err != nil {
		t.Fatalf("unregistered physical bytes: %t %v", exists, err)
	}
	if _, err := s.GetAssetByPath(ctx, repo.ID, "cancelled"); !domain.IsCode(err, domain.ErrCodeNotFound) {
		t.Fatalf("uncommitted asset: %v", err)
	}
	if deleted, err := s.CollectBlob(ctx, b, backend.Exists, backend.Delete); !deleted || err != nil {
		t.Fatalf("collect abandoned write: %t %v", deleted, err)
	}
	if exists, err := backend.Exists(ctx, b.StorageKey); exists || err != nil {
		t.Fatalf("orphan survived: %t %v", exists, err)
	}
}

func makeBlobDue(t *testing.T, s *Store, id domain.BlobID) {
	t.Helper()
	if _, err := s.pool.Exec(t.Context(), "UPDATE pending_blob_deletes SET retry_after=now() WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
}

func TestLiveBlobUnconfirmedWriteCanArriveAfterSweep(t *testing.T) {
	s, repo, _ := usageFixtureForDSN(t, blobTestDSN())
	ctx := t.Context()
	backend, err := fs.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const digest = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	blob := domain.Blob{ID: domain.NewBlobID(), PoolID: repo.PoolID, SHA256: digest, StorageKey: digest + "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}
	if _, err := s.PrepareBlobWrite(ctx, blob); err != nil {
		t.Fatal(err)
	}
	makeBlobDue(t, s, blob.ID)
	remove := func(ctx context.Context, key string) error { t.Error("absent in-flight write was claimed"); return nil }
	if deleted, err := s.CollectBlob(ctx, blob, backend.Exists, remove); deleted || err != nil {
		t.Fatalf("sweep before write: %t %v", deleted, err)
	}
	if _, err := backend.PutWithKey(ctx, strings.NewReader("late bytes"), func(spi.BlobDigest) (string, error) { return blob.StorageKey, nil }); err != nil {
		t.Fatal(err)
	}
	makeBlobDue(t, s, blob.ID)
	if deleted, err := s.CollectBlob(ctx, blob, backend.Exists, backend.Delete); deleted || err != nil {
		t.Fatalf("unconfirmed write must stay tracked: %t %v", deleted, err)
	}
	if exists, err := backend.Exists(ctx, blob.StorageKey); exists || err != nil {
		t.Fatalf("late object not reclaimed: %t %v", exists, err)
	}
	if _, err := s.CommitBlobWrite(ctx, blob); !domain.IsCode(err, domain.ErrCodeConflict) {
		t.Fatalf("writer must not publish collected key: %v", err)
	}
	if err := s.ConfirmUnpublishedBlobWrite(ctx, blob.ID); err != nil {
		t.Fatal(err)
	}
	if deleted, err := s.CollectBlob(ctx, blob, backend.Exists, backend.Delete); !deleted || err != nil {
		t.Fatalf("finalize confirmed write: %t %v", deleted, err)
	}
}

func TestLiveBlobCommitCanWinDuringGCPresenceCheck(t *testing.T) {
	s, repo, _ := usageFixtureForDSN(t, blobTestDSN())
	ctx := t.Context()
	const digest = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	blob := domain.Blob{ID: domain.NewBlobID(), PoolID: repo.PoolID, SHA256: digest, StorageKey: digest + "dddddddddddddddddddddddddddddddd"}
	if _, err := s.PrepareBlobWrite(ctx, blob); err != nil {
		t.Fatal(err)
	}
	makeBlobDue(t, s, blob.ID)
	deleted, err := s.CollectBlob(ctx, blob, func(ctx context.Context, key string) (bool, error) {
		saved, err := s.CommitBlobWrite(ctx, blob)
		if err != nil || saved.ObjectKey() != key {
			t.Fatalf("commit while GC checks key: %s %v", saved.ObjectKey(), err)
		}
		return true, nil
	}, func(ctx context.Context, key string) error {
		t.Error("GC deleted a generation whose write won")
		return nil
	})
	if deleted || err != nil {
		t.Fatalf("collector after write committed: %t %v", deleted, err)
	}
	if _, err := s.pool.Exec(ctx, "DELETE FROM blobs WHERE id=$1", blob.ID); err != nil {
		t.Fatal(err)
	}
}

func newBlobTestKernel(t *testing.T, options core.KernelOptions) *core.Kernel {
	t.Helper()
	k := core.NewKernel(options)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := k.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	return k
}
