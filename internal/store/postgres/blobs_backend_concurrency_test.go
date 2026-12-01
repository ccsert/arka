package postgres

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/retention"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/internal/storage/fs"
)

type pausedBlobDelete struct {
	spi.BlobStore
	before func(context.Context, string) error
}

func (b pausedBlobDelete) Delete(ctx context.Context, key string) error {
	if err := b.before(ctx, key); err != nil {
		return err
	}
	return b.BlobStore.Delete(ctx, key)
}

func TestLiveBlobGCRejectsCachedBackendAfterPoolUpdate(t *testing.T) {
	s := openIdentityTestStore(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	rootX, rootY := t.TempDir(), t.TempDir()
	poolA, repoA := sharedBackendRepository(t, s, "fs", fs.Config{RootDir: rootX})
	_, repoB := sharedBackendRepository(t, s, "fs", fs.Config{RootDir: rootX})
	kernel := newBlobTestKernel(t, core.KernelOptions{Store: s, BlobStores: s.blobStores})
	cached, err := kernel.ResolveBlobStore(ctx, poolA.ID)
	if err != nil {
		t.Fatal(err)
	}
	trigger := putLegacyPayload(t, cached, "first candidate primes pool A client")
	shared := putLegacyPayload(t, cached, "second candidate is shared with pool B")
	orphanLegacyAsset(t, s, repoA, trigger)
	orphan := orphanLegacyAsset(t, s, repoA, shared)
	attachLegacyAsset(t, s, repoB, shared)

	firstDelete, updated := make(chan struct{}), make(chan struct{})
	var release sync.Once
	defer release.Do(func() { close(updated) })
	var resolutions int
	cachedWithBarrier := pausedBlobDelete{BlobStore: cached, before: func(ctx context.Context, key string) error {
		if key == trigger.SHA256 {
			close(firstDelete)
			select {
			case <-updated:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	}}
	stale := retention.NewService(s, s, s, func(context.Context, domain.PoolID) (spi.BlobStore, error) {
		resolutions++
		return cachedWithBarrier, nil
	}, nil)
	ctx = spi.WithPendingBlobGC(ctx)
	actor := domain.Principal{Role: domain.RoleAdmin, Authenticated: true, UserID: domain.NewUserID()}
	type gcResult struct {
		value domain.BlobGCResult
		err   error
	}
	done := make(chan gcResult, 1)
	var worker sync.WaitGroup
	t.Cleanup(worker.Wait)
	worker.Go(func() {
		res, err := stale.RunBlobGC(ctx, actor, false, 2)
		done <- gcResult{res, err}
	})
	select {
	case <-firstDelete:
	case got := <-done:
		t.Fatalf("GC returned before the first physical delete: %+v", got)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	poolA.Config, err = json.Marshal(fs.Config{RootDir: rootY})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdatePool(ctx, poolA); err != nil {
		t.Fatal(err)
	}
	release.Do(func() { close(updated) })
	got := <-done
	if got.value.DeletedBlobs != 0 || got.err == nil || resolutions != 2 {
		t.Fatalf("cached client was not rejected: result=%+v resolutions=%d err=%v", got.value, resolutions, got.err)
	}
	assertDeletionDeferred(t, s, orphan.ID)
	assertLegacyDownload(t, kernel, repoB, shared, "second candidate is shared with pool B")

	fresh, err := fs.New(rootY)
	if err != nil {
		t.Fatal(err)
	}
	putLegacyPayload(t, fresh, "second candidate is shared with pool B")
	makeBlobDue(t, s, orphan.ID)
	retry := retention.NewService(s, s, s, func(context.Context, domain.PoolID) (spi.BlobStore, error) {
		return fresh, nil
	}, nil)
	result, err := retry.RunBlobGC(ctx, actor, false, 1)
	if err != nil || result.DeletedBlobs != 1 {
		t.Fatalf("retry with the confirmed pool location: result=%+v err=%v", result, err)
	}
	assertLegacyDownload(t, kernel, repoB, shared, "second candidate is shared with pool B")
}

func TestLiveBlobGCSymlinkRetargetAndRefresh(t *testing.T) {
	for _, at := range []string{"after_claim", "peer_before_claim"} {
		t.Run(at, func(t *testing.T) {
			s := openIdentityTestStore(t)
			ctx := t.Context()
			rootX, rootY := t.TempDir(), t.TempDir()
			link := filepath.Join(t.TempDir(), "linked")
			target := rootX
			if at == "peer_before_claim" {
				target = rootY
			}
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
			x, err := fs.New(rootX)
			if err != nil {
				t.Fatal(err)
			}
			y, err := fs.New(rootY)
			if err != nil {
				t.Fatal(err)
			}
			poolA, repoA := sharedBackendRepository(t, s, "fs", fs.Config{RootDir: rootX})
			poolB, repoB := sharedBackendRepository(t, s, "fs", fs.Config{RootDir: link})
			oldB := assertEncryptedBackendIdentity(t, s, poolB.ID)
			clientB, err := fs.New(link)
			if err != nil {
				t.Fatal(err)
			}
			data := "legacy bytes survive a retargeted alias"
			digest := putLegacyPayload(t, x, data)
			putLegacyPayload(t, y, data)
			retarget := func(target string) {
				t.Helper()
				if err := os.Remove(link); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, link); err != nil {
					t.Fatal(err)
				}
			}
			switch at {
			case "after_claim":
				orphan := orphanLegacyAsset(t, s, repoB, digest)
				result, err := s.CollectBlob(ctx, orphan, func(ctx context.Context, key string) error {
					retarget(rootY)
					return clientB.Delete(ctx, key)
				})
				if result || err == nil {
					t.Fatalf("changed directory must abort physical deletion: %t %v", result, err)
				}
				assertDeletionDeferred(t, s, orphan.ID)
			case "peer_before_claim":
				attachLegacyAsset(t, s, repoB, digest)
				orphan := orphanLegacyAsset(t, s, repoA, digest)
				retarget(rootX)
				result, err := s.CollectBlob(ctx, orphan, func(ctx context.Context, key string) error {
					t.Error("a drifted peer must defer physical deletion")
					return x.Delete(ctx, key)
				})
				if result || err != nil {
					t.Fatalf("expected deferred claim: %t %v", result, err)
				}
				assertDeletionDeferred(t, s, orphan.ID)
			}
			for _, store := range []*fs.Store{x, y} {
				if exists, err := store.Exists(ctx, digest.SHA256); !exists || err != nil {
					t.Fatalf("legacy bytes did not survive: exists=%t err=%v", exists, err)
				}
			}
			if err := s.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
			current := assertEncryptedBackendIdentity(t, s, poolB.ID)
			if current == oldB || (current == assertEncryptedBackendIdentity(t, s, poolA.ID)) != (at == "peer_before_claim") {
				t.Fatal("startup refresh did not update the drifted FS identity")
			}
		})
	}
}

func TestLiveBlobGCConcurrentSharedLegacyClaims(t *testing.T) {
	s := openIdentityTestStore(t)
	ctx := t.Context()
	root := t.TempDir()
	backend, err := fs.New(root)
	if err != nil {
		t.Fatal(err)
	}
	_, repoA := sharedBackendRepository(t, s, "fs", fs.Config{RootDir: root})
	_, repoB := sharedBackendRepository(t, s, "fs", fs.Config{RootDir: root})
	digest := putLegacyPayload(t, backend, "collect once across two pools")
	a := orphanLegacyAsset(t, s, repoA, digest)
	b := orphanLegacyAsset(t, s, repoB, digest)

	var physical atomic.Int32
	var ready, workers sync.WaitGroup
	ready.Add(2)
	start := make(chan struct{})
	for _, candidate := range []domain.Blob{a, b} {
		workers.Go(func() {
			ready.Done()
			<-start
			collected, err := s.CollectBlob(ctx, candidate, func(ctx context.Context, key string) error {
				physical.Add(1)
				return backend.Delete(ctx, key)
			})
			if !collected || err != nil {
				t.Errorf("concurrent claim %s did not collect: %t %v", candidate.ID, collected, err)
			}
		})
	}
	ready.Wait()
	close(start)
	workers.Wait()
	if physical.Load() != 1 {
		t.Fatalf("expected one physical delete, got %d", physical.Load())
	}
}

func TestLiveBlobGCGenerationIgnoresUnbackfilledBackend(t *testing.T) {
	s := openIdentityTestStore(t)
	ctx := t.Context()
	root := t.TempDir()
	backend, err := fs.New(root)
	if err != nil {
		t.Fatal(err)
	}
	_, repoA := sharedBackendRepository(t, s, "fs", fs.Config{RootDir: root})
	poolB, repoB := sharedBackendRepository(t, s, "fs", fs.Config{RootDir: root})

	payload := "generation key and an older digest address"
	legacy := putLegacyPayload(t, backend, payload)
	attachLegacyAsset(t, s, repoB, legacy)
	if _, err := s.pool.Exec(ctx, "UPDATE storage_pools SET backend_identity='' WHERE id=$1", poolB.ID); err != nil {
		t.Fatal(err)
	}
	key := legacy.SHA256 + strings.Repeat("a", 32)
	if _, err := backend.PutWithKey(ctx, strings.NewReader(payload), func(spi.BlobDigest) (string, error) { return key, nil }); err != nil {
		t.Fatal(err)
	}
	generation, err := s.UpsertBlob(ctx, domain.Blob{PoolID: repoA.PoolID, SHA256: legacy.SHA256, StorageKey: key, SizeBytes: legacy.SizeBytes})
	if err != nil {
		t.Fatal(err)
	}
	if collected, err := s.CollectBlob(ctx, generation, backend.Delete); !collected || err != nil {
		t.Fatalf("generation collection: %t %v", collected, err)
	}
	if exists, err := backend.Exists(ctx, key); exists || err != nil {
		t.Fatalf("generation survived: %t %v", exists, err)
	}
	kernel := newBlobTestKernel(t, core.KernelOptions{Store: s, BlobStores: s.blobStores})
	assertLegacyDownload(t, kernel, repoB, legacy, payload)
}

func putLegacyPayload(t *testing.T, store spi.BlobStore, data string) spi.BlobDigest {
	t.Helper()
	digest, err := store.Put(t.Context(), strings.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return digest
}

func orphanLegacyAsset(t *testing.T, s *Store, repo domain.Repository, digest spi.BlobDigest) domain.Blob {
	t.Helper()
	blob := attachLegacyAsset(t, s, repo, digest)
	if err := s.DeleteAssetByPath(t.Context(), repo.ID, digest.SHA256); err != nil {
		t.Fatal(err)
	}
	return blob
}

func assertDeletionDeferred(t *testing.T, s *Store, id domain.BlobID) {
	t.Helper()
	var deferred bool
	if err := s.pool.QueryRow(t.Context(), "SELECT owner_pid IS NULL AND retry_after > now() FROM pending_blob_deletes WHERE id=$1", id).
		Scan(&deferred); err != nil || !deferred {
		t.Fatalf("expected durable pending deletion: %t %v", deferred, err)
	}
}

func assertLegacyDownload(t *testing.T, k *core.Kernel, repo domain.Repository, digest spi.BlobDigest, want string) {
	t.Helper()
	_, body, err := k.GetAsset(t.Context(), repo, digest.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	got, err := io.ReadAll(body)
	if err != nil || string(got) != want {
		t.Fatalf("downloaded %q, expected %q: %v", got, want, err)
	}
}

func TestLiveBlobGCPeerSwitchAfterClaim(t *testing.T) {
	for _, mode := range []string{"pool_update", "filesystem_alias", "update_during_physical_guard"} {
		t.Run(mode, func(t *testing.T) {
			s := openIdentityTestStore(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			rootX, rootY := t.TempDir(), t.TempDir()
			poolA, repoA := sharedBackendRepository(t, s, "fs", fs.Config{RootDir: rootX})
			peerRoot := rootY
			if mode == "filesystem_alias" {
				peerRoot = filepath.Join(t.TempDir(), "peer")
				if err := os.Symlink(rootY, peerRoot); err != nil {
					t.Fatal(err)
				}
			}
			poolB, repoB := sharedBackendRepository(t, s, "fs", fs.Config{RootDir: peerRoot})
			kernel := newBlobTestKernel(t, core.KernelOptions{Store: s, BlobStores: s.blobStores})
			backend, err := kernel.ResolveBlobStore(ctx, poolA.ID)
			if err != nil {
				t.Fatal(err)
			}
			const payload = "the peer begins referencing the claimed physical key"
			digest := putLegacyPayload(t, backend, payload)
			orphan := orphanLegacyAsset(t, s, repoA, digest)
			attachLegacyAsset(t, s, repoB, digest)
			poolB.Config, err = json.Marshal(fs.Config{RootDir: rootX})
			if err != nil {
				t.Fatal(err)
			}

			ready, proceed := make(chan struct{}), make(chan struct{})
			type result struct {
				collected bool
				err       error
			}
			results := make(chan result, 1)
			var workers sync.WaitGroup
			t.Cleanup(workers.Wait)
			workers.Go(func() {
				collected, err := s.CollectBlob(ctx, orphan, func(ctx context.Context, key string) error {
					if mode == "update_during_physical_guard" {
						if err := spi.CheckBlobDeletionIdentity(ctx, spi.BlobDeletionIdentity(ctx)); err != nil {
							return err
						}
					}
					close(ready)
					select {
					case <-proceed:
					case <-ctx.Done():
						return ctx.Err()
					}
					if mode == "update_during_physical_guard" {
						return context.Canceled
					}
					return backend.Delete(ctx, key)
				})
				results <- result{collected, err}
			})
			select {
			case <-ready:
			case early := <-results:
				t.Fatalf("GC stopped before the deletion barrier: %+v", early)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			switch mode {
			case "filesystem_alias":
				replacement := peerRoot + ".new"
				if err := os.Symlink(rootX, replacement); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(replacement, peerRoot); err != nil {
					t.Fatal(err)
				}
			case "update_during_physical_guard":
				if _, err := s.UpdatePool(ctx, poolB); !domain.IsCode(err, domain.ErrCodeConflict) {
					t.Fatalf("a pool update must retry while physical deletion is guarded: %v", err)
				}
			default:
				if _, err := s.UpdatePool(ctx, poolB); err != nil {
					t.Fatal(err)
				}
			}
			close(proceed)
			got := <-results
			if got.collected || got.err == nil {
				t.Fatalf("physical deletion should be deferred: %+v", got)
			}
			assertDeletionDeferred(t, s, orphan.ID)
			switch mode {
			case "update_during_physical_guard":
				if _, err := s.UpdatePool(ctx, poolB); err != nil {
					t.Fatal(err)
				}
			case "filesystem_alias":
				if err := s.Migrate(ctx); err != nil {
					t.Fatal(err)
				}
			}
			assertLegacyDownload(t, kernel, repoB, digest, payload)
			makeBlobDue(t, s, orphan.ID)
			if collected, err := s.CollectBlob(ctx, orphan, func(context.Context, string) error {
				t.Error("the retry must only remove the obsolete pool record")
				return nil
			}); !collected || err != nil {
				t.Fatalf("retry after the backends are shared: %t %v", collected, err)
			}
			assertLegacyDownload(t, kernel, repoB, digest, payload)
		})
	}
}
