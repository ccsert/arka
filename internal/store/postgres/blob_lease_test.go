package postgres

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/internal/storage/fs"
)

type pausedBlobWrite struct {
	*fs.Store
	written chan struct{}
	release chan struct{}
}

func (s pausedBlobWrite) PutWithKey(ctx context.Context, r io.Reader, prepare func(spi.BlobDigest) (string, error)) (spi.BlobDigest, error) {
	digest, err := s.Store.PutWithKey(ctx, r, prepare)
	if err != nil {
		return digest, err
	}
	close(s.written)
	select {
	case <-s.release:
		return digest, nil
	case <-ctx.Done():
		return digest, ctx.Err()
	}
}

func TestLiveBlobSlowWriteSurvivesGC(t *testing.T) {
	s, repo, _ := usageFixtureForDSN(t, blobTestDSN())
	cleanupBlobTestRows(t, s, repo)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	fsStore, err := fs.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	backend := pausedBlobWrite{Store: fsStore, written: make(chan struct{}), release: make(chan struct{})}
	k := newBlobTestKernel(t, core.KernelOptions{Store: s, DefaultPoolID: repo.PoolID, DefaultBlobStore: backend})
	const payload = "successful storage response deliberately held"
	result := make(chan error, 1)
	go func() {
		defer close(result)
		_, err := k.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: "slow", Body: strings.NewReader(payload)})
		result <- err
	}()
	defer func() {
		cancel()
		for range result {
		}
	}()
	select {
	case <-backend.written:
	case err := <-result:
		t.Fatalf("upload ended before storage acknowledged: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var intent domain.Blob
	if err := s.pool.QueryRow(ctx, "SELECT id,sha256,storage_key FROM pending_blob_deletes WHERE pool_id=$1", repo.PoolID).Scan(&intent.ID, &intent.SHA256, &intent.StorageKey); err != nil {
		t.Fatal(err)
	}
	intent.PoolID = repo.PoolID
	makeBlobDue(t, s, intent.ID)
	assertBlobCandidate(t, s, intent.ID, false)
	var attempted bool
	deleted, err := s.CollectBlob(ctx, intent, func(ctx context.Context, key string) error {
		attempted = true
		return backend.Delete(ctx, key)
	})
	close(backend.release)
	if err := <-result; err != nil {
		t.Errorf("upload failed after GC: %v", err)
	}
	if attempted || deleted || err != nil {
		t.Fatalf("GC took an active upload: attempted=%t deleted=%t err=%v", attempted, deleted, err)
	}
	assertBlobDownload(t, ctx, k, repo, "slow", payload)
}

func assertBlobDownload(t *testing.T, ctx context.Context, k *core.Kernel, repo domain.Repository, path, want string) {
	t.Helper()
	_, body, err := k.GetAsset(ctx, repo, path)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	got, err := io.ReadAll(body)
	if err != nil || string(got) != want {
		t.Fatalf("download %q: %q %v", path, got, err)
	}
}

func cleanupBlobTestRows(t *testing.T, s *Store, repo domain.Repository) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := s.pool.Exec(ctx, "DELETE FROM assets WHERE repo_id=$1", repo.ID); err != nil {
			t.Error(err)
		}
		if _, err := s.pool.Exec(ctx, "DELETE FROM blobs WHERE pool_id=$1", repo.PoolID); err != nil {
			t.Error(err)
		}
		if _, err := s.pool.Exec(ctx, "DELETE FROM pending_blob_deletes WHERE pool_id=$1", repo.PoolID); err != nil {
			t.Error(err)
		}
	})
}

func TestLiveBlobAbandonedIntentCanBeFinalized(t *testing.T) {
	s, _, _ := usageFixtureForDSN(t, blobTestDSN())
	for _, physical := range []bool{true, false} {
		name := "missing"
		if physical {
			name = "object_exists"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			pool, err := s.CreatePool(ctx, domain.StoragePool{Name: domain.NewPoolID().String(), Driver: "fs"})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_, _ = s.pool.Exec(context.Background(), "DELETE FROM pending_blob_deletes WHERE pool_id=$1", pool.ID)
				_ = s.DeletePool(context.Background(), pool.ID)
			})
			backend, err := fs.New(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			const digest = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
			blob := domain.Blob{ID: domain.NewBlobID(), PoolID: pool.ID, SHA256: digest, StorageKey: digest + "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}
			if _, err := s.PrepareBlobWrite(ctx, blob, nil); err != nil {
				t.Fatal(err)
			}
			if _, err := s.pool.Exec(ctx, "UPDATE pending_blob_deletes SET lease_expires_at=now()+interval '5 seconds' WHERE id=$1", blob.ID); err != nil {
				t.Fatal(err)
			}
			if err := s.RenewBlobWriteLease(ctx, blob.ID); err != nil {
				t.Fatal(err)
			}
			var renewed bool
			if err := s.pool.QueryRow(ctx, "SELECT lease_expires_at > now()+interval '30 seconds' AND retry_after>lease_expires_at FROM pending_blob_deletes WHERE id=$1", blob.ID).Scan(&renewed); err != nil || !renewed {
				t.Fatalf("lease was not renewed with a cleanup grace: %t %v", renewed, err)
			}
			if physical {
				if _, err := backend.PutWithKey(ctx, strings.NewReader("abandoned bytes"), func(spi.BlobDigest) (string, error) { return blob.StorageKey, nil }); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := s.pool.Exec(ctx, "UPDATE pending_blob_deletes SET lease_expires_at=now()-interval '2 minutes',retry_after=now() WHERE id=$1", blob.ID); err != nil {
				t.Fatal(err)
			}
			if err := s.RenewBlobWriteLease(ctx, blob.ID); !domain.IsCode(err, domain.ErrCodeConflict) {
				t.Fatalf("expired lease was renewed: %v", err)
			}
			if _, err := s.CommitBlobWrite(ctx, blob, nil); !domain.IsCode(err, domain.ErrCodeConflict) {
				t.Fatalf("expired writer was published: %v", err)
			}
			assertBlobCandidate(t, s, blob.ID, true)
			if done, err := s.CollectBlob(ctx, blob, backend.Delete); !done || err != nil {
				t.Fatalf("finalize abandoned intent: %t %v", done, err)
			}
			if exists, err := backend.Exists(ctx, blob.StorageKey); exists || err != nil {
				t.Fatalf("object survived: %t %v", exists, err)
			}
			if err := s.DeletePool(ctx, pool.ID); err != nil {
				t.Fatalf("empty pool still blocked: %v", err)
			}
		})
	}
}

func TestLiveBlobReuploadRepairsMissingObject(t *testing.T) {
	for _, name := range []string{"legacy", "generation"} {
		t.Run(name, func(t *testing.T) {
			s, repo, _ := usageFixtureForDSN(t, blobTestDSN())
			cleanupBlobTestRows(t, s, repo)
			ctx := t.Context()
			backend, err := fs.New(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			registry := spi.NewBlobStoreRegistry()
			registry.MustRegister("fs", func(context.Context, json.RawMessage) (spi.BlobStore, error) { return backend, nil })
			k := newBlobTestKernel(t, core.KernelOptions{Store: s, DefaultPoolID: repo.PoolID, DefaultBlobStore: backend, BlobStores: registry})
			const payload = "original referenced bytes"
			if name == "legacy" {
				digest, err := backend.Put(ctx, strings.NewReader(payload))
				if err != nil {
					t.Fatal(err)
				}
				if _, err := s.UpsertBlob(ctx, domain.Blob{PoolID: repo.PoolID, SHA256: digest.SHA256, SizeBytes: digest.SizeBytes}); err != nil {
					t.Fatal(err)
				}
			}
			put := func(path string) domain.Asset {
				t.Helper()
				asset, err := k.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: path, Body: strings.NewReader(payload)})
				if err != nil {
					t.Fatal(err)
				}
				return asset
			}
			original := put("original")
			if (original.StorageKey == "") != (name == "legacy") {
				t.Fatalf("unexpected initial address %s", original.ObjectKey())
			}
			if err := backend.Delete(ctx, original.ObjectKey()); err != nil {
				t.Fatal(err)
			}
			repaired := put("retransmission")
			if repaired.BlobID != original.BlobID || repaired.ObjectKey() == original.ObjectKey() {
				t.Fatalf("repair did not preserve the reference and change its address: %+v", repaired)
			}
			var retired domain.Blob
			if err := s.pool.QueryRow(ctx, "SELECT id,sha256,COALESCE(storage_key,'') FROM pending_blob_deletes WHERE pool_id=$1", repo.PoolID).Scan(&retired.ID, &retired.SHA256, &retired.StorageKey); err != nil {
				t.Fatal(err)
			}
			retired.PoolID = repo.PoolID
			if retired.ObjectKey() != original.ObjectKey() {
				t.Fatalf("wrong retired address: %s", retired.ObjectKey())
			}
			if done, err := s.CollectBlob(ctx, retired, backend.Delete); !done || err != nil {
				t.Fatalf("retired address: %t %v", done, err)
			}
			assertBlobDownload(t, ctx, k, repo, original.Path, payload)
			assertBlobDownload(t, ctx, k, repo, repaired.Path, payload)
		})
	}
}
