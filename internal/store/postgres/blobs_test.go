package postgres

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/jackc/pgx/v5"
)

func TestLiveBlobCollectionAndPublication(t *testing.T) {
	s, repo, asset := usageFixture(t)
	peer, otherRepo, otherAsset := usageFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	blob := domain.Blob{ID: asset.BlobID, PoolID: repo.PoolID, SHA256: "fixture"}
	var calls int
	remove := func(context.Context) error {
		calls++
		return nil
	}

	deleted, err := s.CollectBlob(ctx, blob, func(ctx context.Context) error {
		// Pause GC after its physical delete. The same digest can have just been
		// written to storage. The publisher must leave a retryable deletion.
		if _, err := s.UpsertBlob(ctx, domain.Blob{PoolID: blob.PoolID, SHA256: blob.SHA256}); !domain.IsCode(err, domain.ErrCodeConflict) {
			t.Errorf("same digest while GC owns it: %v", err)
		}
		if other, err := peer.UpsertBlob(ctx, domain.Blob{PoolID: otherRepo.PoolID, SHA256: blob.SHA256}); err != nil || other.ID != otherAsset.BlobID {
			t.Errorf("same digest in another pool should stay independent: blob=%+v err=%v", other, err)
		}
		// A stale GC listing cannot start a second Delete.
		if collected, err := peer.CollectBlob(ctx, blob, remove); collected || err != nil {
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

	if deleted, err = s.CollectBlob(ctx, blob, remove); !deleted || err != nil || calls != 1 {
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
		if collected, err := peer.CollectBlob(ctx, replacement, remove); collected || err != nil {
			t.Errorf("collector during asset commit: collected=%t err=%v", collected, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, candidate := range []domain.Blob{blob, replacement} {
		if deleted, err = s.CollectBlob(ctx, candidate, remove); deleted || err != nil || calls != 1 {
			t.Fatalf("referenced replacement: deleted=%t calls=%d err=%v", deleted, calls, err)
		}
	}
}

func TestLiveBlobCollectionRecoversPendingDeletion(t *testing.T) {
	s, repo, asset := usageFixture(t)
	ctx := t.Context()
	blob := domain.Blob{ID: asset.BlobID, PoolID: repo.PoolID, SHA256: "fixture"}

	unavailable := errors.New("object store unavailable")
	if deleted, err := s.CollectBlob(ctx, blob, func(context.Context) error {
		return unavailable
	}); deleted || !errors.Is(err, unavailable) {
		t.Fatalf("physical deletion failure: deleted=%t err=%v", deleted, err)
	}
	assertBlobCandidate(t, s, blob.ID, true)

	// Stop a collector after its claim commits without finalizing the deletion.
	collector, err := pgx.Connect(ctx, os.Getenv("ARKA_TEST_USAGE_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer collector.Close(context.Background())
	if claimed, err := claimBlobDeletion(ctx, collector, blob); !claimed || err != nil {
		t.Fatalf("claim pending retry: claimed=%t err=%v", claimed, err)
	}
	assertBlobCandidate(t, s, blob.ID, false)
	var stopped bool
	if err := s.pool.QueryRow(ctx, "SELECT pg_terminate_backend($1, 3000)", collector.PgConn().PID()).Scan(&stopped); err != nil || !stopped {
		t.Fatalf("terminate collector: stopped=%t err=%v", stopped, err)
	}
	assertBlobCandidate(t, s, blob.ID, true)

	if deleted, err := s.CollectBlob(ctx, blob, func(context.Context) error { return nil }); !deleted || err != nil {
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
