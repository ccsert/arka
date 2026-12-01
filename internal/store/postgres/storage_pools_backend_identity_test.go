package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/storage/fs"
)

func TestStoragePoolBackendIdentityIgnoresCredentials(t *testing.T) {
	registry := identityTestRegistry()
	for _, tc := range []struct {
		driver, base, equivalent, distinct, unknown string
	}{
		{
			driver:     "s3",
			base:       `{"endpoint":"https://S3.example.test:443/base/","bucket":"blobs","accessKey":"first","secretKey":"first-secret","pathStyle":true}`,
			equivalent: `{"endpoint":"https://s3.example.test/base?token=secret","bucket":"blobs","region":"us-east-2","accessKey":"second","secretKey":"second-secret","pathStyle":true}`,
			distinct:   `{"endpoint":"https://s3.example.test/base-other","bucket":"blobs"}`,
			unknown:    `{"endpoint":"/missing-authority","bucket":"blobs"}`,
		},
		{
			driver:     "azure_blob",
			base:       `{"accountName":"example","container":"blobs","prefix":"versions/","authMode":"shared_key","accountKey":"first-secret"}`,
			equivalent: `{"accountName":"other","endpoint":"https://EXAMPLE.blob.core.windows.net:443/","container":"blobs","prefix":"versions","authMode":"sas","sasToken":"sig=second-secret"}`,
			distinct:   `{"accountName":"example","container":"blobs","prefix":"Versions"}`,
			unknown:    `{"accountName":"example","endpoint":"https://example.blob.core.windows.net/?sig=secret","container":"blobs"}`,
		},
	} {
		t.Run(tc.driver, func(t *testing.T) {
			base := registry.BackendIdentity(tc.driver, json.RawMessage(tc.base))
			if base == "" || registry.BackendIdentity(tc.driver, json.RawMessage(tc.equivalent)) != base {
				t.Fatal("expected the same fingerprint for equivalent backend locations with different credentials")
			}
			if distinct := registry.BackendIdentity(tc.driver, json.RawMessage(tc.distinct)); distinct == "" || distinct == base {
				t.Fatal("expected a different fingerprint for distinct backend locations")
			}
			if registry.BackendIdentity(tc.driver, json.RawMessage(tc.unknown)) != "" {
				t.Fatal("an unusable endpoint must remain unidentified")
			}
		})
	}
}

func TestLiveBlobBackendIdentityPoolUpdate(t *testing.T) {
	s := openIdentityTestStore(t)
	ctx := t.Context()
	pool, _ := sharedBackendRepository(t, s, "fs", struct{}{})
	var err error
	var original string
	if err := s.pool.QueryRow(ctx, "SELECT backend_identity FROM storage_pools WHERE id=$1", pool.ID).Scan(&original); err != nil || original != "" {
		t.Fatalf("empty config: identity=%q err=%v", original, err)
	}

	var prior string
	for _, dir := range []string{"original", "relocated"} {
		root := filepath.Join(t.TempDir(), dir)
		if err := os.Mkdir(root, 0o755); err != nil {
			t.Fatal(err)
		}
		pool.Config, err = json.Marshal(struct {
			RootDir string `json:"rootDir"`
		}{RootDir: root})
		if err != nil {
			t.Fatal(err)
		}
		// The persisted driver is authoritative even if the request omits it.
		pool.Driver = ""
		pool, err = s.UpdatePool(ctx, pool)
		if err != nil {
			t.Fatal(err)
		}
		got := assertEncryptedBackendIdentity(t, s, pool.ID)
		if got == prior || pool.Driver != "fs" {
			t.Fatal("pool update did not persist a distinct FS fingerprint")
		}
		prior = got
	}
}

func TestStoragePoolBackendIdentityUnifiesS3Addressing(t *testing.T) {
	registry := identityTestRegistry()
	pathStyle := json.RawMessage(`{"endpoint":"http://TENANT.example.test:80","bucket":"assets","pathStyle":true}`)
	virtualHost := json.RawMessage(`{"endpoint":"http://example.test/assets/","bucket":"tenant","pathStyle":false}`)
	pathIdentity := registry.BackendIdentity("s3", pathStyle)
	if pathIdentity == "" || registry.BackendIdentity("s3", virtualHost) != pathIdentity {
		t.Fatal("the same object request prefix should have one S3 backend identity")
	}
}

func TestStoragePoolBackendIdentityUnifiesDirectoryAliases(t *testing.T) {
	registry := identityTestRegistry()
	base := t.TempDir()
	root, alias := filepath.Join(base, "Canonical"), filepath.Join(base, "canonical")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	// This spells the same directory on case-insensitive filesystems. On
	// case-sensitive filesystems, create an explicit alias for the same root.
	if _, err := os.Stat(alias); os.IsNotExist(err) {
		if err := os.Symlink(root, alias); err != nil {
			t.Fatal(err)
		}
	} else if err != nil {
		t.Fatal(err)
	}
	config := func(path string) json.RawMessage {
		t.Helper()
		value, err := json.Marshal(map[string]string{"rootDir": path})
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	identity := registry.BackendIdentity("fs", config(root))
	if identity == "" || registry.BackendIdentity("fs", config(alias)) != identity {
		t.Fatal("aliases of the same directory should have one filesystem backend identity")
	}
}

func TestLiveBlobBackendIdentityStartupWaitsForGC(t *testing.T) {
	primary := openIdentityTestStore(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	pool, _ := sharedBackendRepository(t, primary, "fs", fs.Config{RootDir: t.TempDir()})
	identity := assertEncryptedBackendIdentity(t, primary, pool.ID)
	if _, err := primary.pool.Exec(ctx, "UPDATE storage_pools SET backend_identity='' WHERE id=$1", pool.ID); err != nil {
		t.Fatal(err)
	}
	starting, err := OpenWithBlobStoreRegistry(ctx, blobTestDSN(), identityTestRegistry())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(starting.Close)

	collector, err := primary.pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer collector.Release()
	if _, err := collector.Exec(ctx, "SELECT pg_advisory_lock_shared(hashtextextended($1, 0))", poolDeleteGuardLock); err != nil {
		t.Fatal(err)
	}
	held := true
	defer func() {
		if held {
			closeCtx, stop := context.WithTimeout(context.Background(), 3*time.Second)
			defer stop()
			_ = collector.Hijack().Close(closeCtx)
		}
	}()

	adminCtx, cancelAdmin := context.WithTimeout(ctx, time.Second)
	_, err = starting.UpdatePool(adminCtx, pool)
	cancelAdmin()
	if !domain.IsCode(err, domain.ErrCodeConflict) || !errors.Is(err, errPoolDeleteGuardBusy) {
		t.Fatalf("management update should immediately report the GC lock conflict: %v", err)
	}

	expiring, expire := context.WithTimeout(ctx, 125*time.Millisecond)
	err = starting.RefreshPoolBackendIdentities(expiring)
	expire()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("startup refresh should respect its context while waiting: %v", err)
	}

	done := make(chan error, 1)
	var worker sync.WaitGroup
	t.Cleanup(worker.Wait)
	worker.Go(func() { done <- starting.Migrate(ctx) })
	select {
	case err := <-done:
		t.Fatalf("migration returned before the collector released its lock: %v", err)
	case <-time.After(200 * time.Millisecond):
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	var unlocked bool
	if err := collector.QueryRow(ctx, "SELECT pg_advisory_unlock_shared(hashtextextended($1, 0))", poolDeleteGuardLock).
		Scan(&unlocked); err != nil || !unlocked {
		t.Fatalf("release collector lock: %t %v", unlocked, err)
	}
	held = false
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("migration should finish after the collector releases its lock: %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if got := assertEncryptedBackendIdentity(t, starting, pool.ID); got != identity {
		t.Fatal("startup did not backfill the expected backend fingerprint")
	}
}
