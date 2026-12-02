package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/sas"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/internal/storage/azure"
	"github.com/ccsert/arka/internal/storage/fs"
	"github.com/ccsert/arka/internal/storage/gcs"
	"github.com/ccsert/arka/internal/storage/s3"
	"github.com/ccsert/arka/internal/testutil/gcstest"
)

func identityTestRegistry() *spi.BlobStoreRegistry {
	registry := spi.NewBlobStoreRegistry()
	registry.MustRegisterWithIdentity("fs", fs.Factory, fs.BackendIdentity)
	registry.MustRegisterWithBackendAliases("s3", s3.Factory, s3.BackendIdentity, s3.BackendAliases)
	registry.MustRegisterWithIdentity("azure_blob", azure.Factory, azure.BackendIdentity)
	registry.MustRegisterWithIdentity("gcs", gcs.Factory, gcs.BackendIdentity)
	return registry
}

func openIdentityTestStore(t *testing.T) *Store {
	t.Helper()
	dsn := blobTestDSN()
	if dsn == "" {
		t.Skip("set ARKA_TEST_USAGE_DATABASE_URL or ARKA_TEST_DATABASE_URL to an isolated PostgreSQL database")
	}
	store, err := OpenWithBlobStoreRegistry(t.Context(), dsn, identityTestRegistry())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	if err := store.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	return store
}

func TestLiveBlobGCS3AddressingAliases(t *testing.T) {
	type route struct {
		endpoint, bucket, host, path string
	}
	for _, tc := range []struct {
		name              string
		path, virtual     route
		strictFingerprint bool
		wantShared        bool
	}{
		{"AWS",
			route{"https://s3.us-west-2.amazonaws.com", "assets", "s3.us-west-2.amazonaws.com", "/assets"},
			route{"https://s3.us-west-2.amazonaws.com", "assets", "assets.s3.us-west-2.amazonaws.com", ""}, true, true},
		{"AWS_prefix",
			route{"https://s3.us-west-2.amazonaws.com/assets", "archive", "s3.us-west-2.amazonaws.com", "/assets/archive"},
			route{"https://s3.us-west-2.amazonaws.com/archive", "assets", "assets.s3.us-west-2.amazonaws.com", "/archive"}, true, true},
		{"AWS_different_buckets",
			route{"https://s3.us-west-2.amazonaws.com/data", "assets", "s3.us-west-2.amazonaws.com", "/data/assets"},
			route{"https://s3.us-west-2.amazonaws.com/data", "assets", "assets.s3.us-west-2.amazonaws.com", "/data"}, true, false},
		{"AWS_global",
			route{"https://s3.us-west-2.amazonaws.com", "assets", "s3.us-west-2.amazonaws.com", "/assets"},
			route{"https://s3.amazonaws.com", "assets", "assets.s3.amazonaws.com", ""}, true, true},
		{"custom",
			route{"http://example.test:9000/data", "assets", "example.test:9000", "/data/assets"},
			route{"http://example.test:9000/data", "assets", "assets.example.test:9000", "/data"}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			s := openIdentityTestStore(t)
			pathConfig := s3.Config{Endpoint: tc.path.endpoint, Bucket: tc.path.bucket, Region: "us-west-2",
				PathStyle: true, AccessKey: "fixture", SecretKey: "fixture-password"}
			virtualConfig := pathConfig
			virtualConfig.Endpoint, virtualConfig.Bucket = tc.virtual.endpoint, tc.virtual.bucket
			virtualConfig.PathStyle = false
			poolA, repoA := sharedBackendRepository(t, s, "s3", pathConfig)
			poolB, repoB := sharedBackendRepository(t, s, "s3", virtualConfig)
			a := assertEncryptedBackendIdentity(t, s, poolA.ID)
			b := assertEncryptedBackendIdentity(t, s, poolB.ID)
			if tc.strictFingerprint && (a == b) != tc.wantShared {
				t.Fatalf("persisted fingerprint equality: got %t, want %t", a == b, tc.wantShared)
			}

			// Validate the production client's request routes and simulate their
			// physical object namespaces locally, without contacting AWS.
			first, err := fs.New(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			const payload = "object addressed by S3 path-style and virtual-hosted style"
			digest := putLegacyPayload(t, first, payload)
			second := first
			if !tc.wantShared {
				second, err = fs.New(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				putLegacyPayload(t, second, payload)
			}
			for _, test := range []struct {
				config s3.Config
				want   route
			}{{pathConfig, tc.path}, {virtualConfig, tc.virtual}} {
				client, err := s3.New(test.config)
				if err != nil {
					t.Fatal(err)
				}
				signed, err := client.PresignGet(ctx, digest.SHA256, time.Minute)
				if err != nil {
					t.Fatal(err)
				}
				u, err := url.Parse(signed)
				wantPath := test.want.path + "/blobs/" + digest.SHA256[:2] + "/" + digest.SHA256[2:4] + "/" + digest.SHA256
				if err != nil || u.Host != test.want.host || u.Path != wantPath {
					t.Fatalf("unexpected S3 request route for %s: %v", test.want.host, err)
				}
			}
			orphan := orphanLegacyAsset(t, s, repoA, digest)
			attachLegacyAsset(t, s, repoB, digest)
			deleted := false
			if collected, err := s.CollectBlob(ctx, orphan, func(claimCtx context.Context, key string) error {
				if tc.wantShared {
					t.Error("the other S3 endpoint still owns the same physical legacy key")
				}
				if err := spi.CheckBlobDeletionIdentity(claimCtx, s3.BackendIdentity(poolA.Config)); err != nil {
					return err
				}
				deleted = true
				return first.Delete(ctx, key)
			}); !collected || err != nil || deleted == tc.wantShared {
				t.Fatalf("collection: collected=%t physical=%t err=%v", collected, deleted, err)
			}
			if exists, err := first.Exists(ctx, digest.SHA256); err != nil || exists != tc.wantShared {
				t.Fatalf("source object: exists=%t err=%v", exists, err)
			}
			registry := spi.NewBlobStoreRegistry()
			registry.MustRegister("s3", func(context.Context, json.RawMessage) (spi.BlobStore, error) { return second, nil })
			kernel := newBlobTestKernel(t, core.KernelOptions{Store: s, BlobStores: registry})
			assertLegacyDownload(t, kernel, repoB, digest, payload)
		})
	}
}

func TestLiveBlobGCGCSLoopbackAliases(t *testing.T) {
	store := openIdentityTestStore(t)
	server := httptest.NewServer(gcstest.New())
	defer server.Close()
	first := gcs.Config{Bucket: "shared-gcs-bucket", Prefix: "archive", Endpoint: server.URL, AuthMode: "anonymous"}
	second := first
	second.Endpoint = strings.Replace(server.URL, "127.0.0.1", "localhost", 1)
	if first.Endpoint == second.Endpoint {
		t.Fatal("expected an IPv4 loopback emulator")
	}
	testSharedLegacyBackend(t, store, "gcs", gcs.Factory, first, second)
}

func TestLiveBlobGCGCSS3InteropProtectsBothPools(t *testing.T) {
	store := openIdentityTestStore(t)
	const bucket, prefix = "shared-gcs-bucket", "archive/legacy"
	native := gcs.Config{Endpoint: "https://www.googleapis.com", Bucket: bucket, Prefix: prefix, AuthMode: "adc"}
	xml := s3.Config{Endpoint: "https://storage.googleapis.com/" + bucket + "/archive", Bucket: "legacy", PathStyle: true}
	nativePool, nativeRepo := sharedBackendRepository(t, store, "gcs", native)
	xmlPool, xmlRepo := sharedBackendRepository(t, store, "s3", xml)
	if gcsID, s3ID := assertEncryptedBackendIdentity(t, store, nativePool.ID), assertEncryptedBackendIdentity(t, store, xmlPool.ID); gcsID != s3ID {
		t.Fatal("native and S3-interoperable pools did not persist the same physical identity")
	}

	// Both configured routes map to this emulated physical bucket.
	emulator := httptest.NewServer(gcstest.New())
	defer emulator.Close()
	backend, err := gcs.New(gcs.Config{Endpoint: emulator.URL, Bucket: bucket, Prefix: prefix, AuthMode: "anonymous"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name         string
		source, peer domain.Repository
	}{{"collect_native", nativeRepo, xmlRepo}, {"collect_s3", xmlRepo, nativeRepo}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			payload := "protected by the other GCS protocol: " + tc.name
			digest := putLegacyPayload(t, backend, payload)
			orphan := orphanLegacyAsset(t, store, tc.source, digest)
			peer := attachLegacyAsset(t, store, tc.peer, digest)
			if collected, err := store.CollectBlob(ctx, orphan, func(_ context.Context, key string) error {
				t.Error("GC tried to delete the object owned by the other protocol")
				return backend.Delete(ctx, key)
			}); !collected || err != nil {
				t.Fatalf("metadata-only collection: collected=%t, err=%v", collected, err)
			}
			rc, err := backend.Open(ctx, digest.SHA256)
			if err != nil {
				t.Fatal(err)
			}
			defer rc.Close()
			body, err := io.ReadAll(rc)
			if err != nil || string(body) != payload {
				t.Fatalf("peer blob bytes were not preserved: %v", err)
			}
			if err := store.DeleteAssetByPath(ctx, tc.peer.ID, digest.SHA256); err != nil {
				t.Fatal(err)
			}
			if collected, err := store.CollectBlob(ctx, peer, func(claim context.Context, key string) error {
				if err := spi.CheckBlobDeletionIdentity(claim, gcs.BackendIdentity(nativePool.Config)); err != nil {
					return err
				}
				return backend.Delete(ctx, key)
			}); !collected || err != nil {
				t.Fatalf("last pool could not reclaim bytes: collected=%t, err=%v", collected, err)
			}
			if exists, err := backend.Exists(ctx, digest.SHA256); exists || err != nil {
				t.Fatalf("physical object after last reference: exists=%t, err=%v", exists, err)
			}
		})
	}
}

func TestLiveBlobGCGCSUnknownGatewayPreservesLegacyObject(t *testing.T) {
	store := openIdentityTestStore(t)
	ctx := t.Context()
	first := gcs.Config{Bucket: "shared-gcs-bucket", Prefix: "archive", AuthMode: "adc"}
	second := first
	second.Endpoint, second.AuthMode = "https://storage-gateway.example", "service_account_json"
	second.ServiceAccountJSON, _ = gcstest.ServiceAccount(t, "")
	_, repoA := sharedBackendRepository(t, store, "gcs", first)
	poolB, repoB := sharedBackendRepository(t, store, "gcs", second)
	// Simulate the old route-specific identity and verify it is cleared by
	// the same startup refresh used in production.
	if _, err := store.pool.Exec(ctx, "UPDATE storage_pools SET backend_identity=$2 WHERE id=$1", poolB.ID, strings.Repeat("1", 64)); err != nil {
		t.Fatal(err)
	}
	if err := store.RefreshPoolBackendIdentities(ctx); err != nil {
		t.Fatal(err)
	}
	var identity string
	if err := store.pool.QueryRow(ctx, "SELECT backend_identity FROM storage_pools WHERE id=$1", poolB.ID).Scan(&identity); err != nil || identity != "" {
		t.Fatalf("gateway identity must be unknown: %q %v", identity, err)
	}
	backend, err := fs.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	digest := putLegacyPayload(t, backend, "same object may be reached through unknown gateway")
	orphan := orphanLegacyAsset(t, store, repoA, digest)
	attachLegacyAsset(t, store, repoB, digest)
	if collected, err := store.CollectBlob(ctx, orphan, func(context.Context, string) error {
		t.Error("GC attempted a physical delete while a peer gateway had unknown identity")
		return nil
	}); collected || err != nil {
		t.Fatalf("expected conservative postponement: collected=%t, err=%v", collected, err)
	}
	var deferred bool
	if err := store.pool.QueryRow(ctx, "SELECT retry_after > now() FROM pending_blob_deletes WHERE id=$1", orphan.ID).Scan(&deferred); err != nil || !deferred {
		t.Fatalf("legacy cleanup was not deferred: %t, %v", deferred, err)
	}
}

func TestLiveBlobGCSharedEncryptedBackends(t *testing.T) {
	store := openIdentityTestStore(t)

	t.Run("FS", func(t *testing.T) {
		base := t.TempDir()
		root, alias := filepath.Join(base, "physical"), filepath.Join(base, "alias")
		if err := os.Mkdir(root, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(root, alias); err != nil {
			t.Fatal(err)
		}
		testSharedLegacyBackend(t, store, "fs", fs.Factory, fs.Config{RootDir: root}, fs.Config{RootDir: alias})
	})
	t.Run("RustFS", func(t *testing.T) {
		endpoint := os.Getenv("ARKA_TEST_S3_ENDPOINT")
		if endpoint == "" {
			endpoint = os.Getenv("ARKA_RUSTFS_ENDPOINT")
		}
		if endpoint == "" {
			t.Skip("set ARKA_TEST_S3_ENDPOINT or ARKA_RUSTFS_ENDPOINT for the live RustFS case")
		}
		access, secret := os.Getenv("ARKA_TEST_S3_ACCESS_KEY"), os.Getenv("ARKA_TEST_S3_SECRET_KEY")
		if access == "" {
			access = "arka-rustfs"
		}
		if secret == "" {
			secret = "arka-rustfs-dev-password"
		}
		first := s3.Config{Endpoint: endpoint, Region: "us-east-1", Bucket: "arka-gc-" + domain.NewBlobID().String(),
			PathStyle: true, AccessKey: access, SecretKey: secret}
		second := first
		second.Endpoint = strings.TrimRight(endpoint, "/") + "/"
		testSharedLegacyBackend(t, store, "s3", s3.Factory, first, second)
	})
	t.Run("Azure_SAS_aliases", func(t *testing.T) {
		endpoint, key := os.Getenv("ARKA_TEST_AZURE_ENDPOINT"), os.Getenv("ARKA_TEST_AZURE_KEY")
		if endpoint == "" || key == "" {
			t.Skip("set an isolated Azure emulator endpoint and account key")
		}
		account := "arkatest"
		credential, err := azblob.NewSharedKeyCredential(account, key)
		if err != nil {
			t.Fatal(err)
		}
		service, err := azblob.NewClientWithSharedKeyCredential(endpoint, credential, nil)
		if err != nil {
			t.Fatal(err)
		}
		name := "arka-gc-" + domain.NewBlobID().String()
		if _, err := service.CreateContainer(t.Context(), name, nil); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := service.DeleteContainer(context.Background(), name, nil); err != nil {
				t.Error(err)
			}
		})
		client := service.ServiceClient().NewContainerClient(name)
		permissions := sas.ContainerPermissions{Read: true, Write: true, Create: true, Delete: true}
		signedURL, err := client.GetSASURL(permissions, time.Now().Add(time.Hour), nil)
		if err != nil {
			t.Fatal(err)
		}
		_, token, ok := strings.Cut(signedURL, "?")
		if !ok {
			t.Fatal("expected a container SAS")
		}
		first := azure.Config{
			AccountName: account, Endpoint: endpoint, Container: name,
			Prefix: "versions", AuthMode: "sas", SASToken: token,
		}
		second := first
		second.AccountName = "aliasaccount"
		testSharedLegacyBackend(t, store, "azure_blob", azure.Factory, first, second)
	})
}

func testSharedLegacyBackend(t *testing.T, store *Store, driver string, factory spi.BlobStoreFactory, firstConfig, secondConfig any) {
	t.Helper()
	ctx := t.Context()
	firstPool, firstRepo := sharedBackendRepository(t, store, driver, firstConfig)
	secondPool, secondRepo := sharedBackendRepository(t, store, driver, secondConfig)
	identity := assertEncryptedBackendIdentity(t, store, firstPool.ID)
	if other := assertEncryptedBackendIdentity(t, store, secondPool.ID); other != identity {
		t.Fatal("equivalent pool locations produced different fingerprints")
	}

	registry := spi.NewBlobStoreRegistry()
	registry.MustRegister(driver, factory)
	kernel := newBlobTestKernel(t, core.KernelOptions{Store: store, BlobStores: registry})
	first, err := kernel.ResolveBlobStore(ctx, firstPool.ID)
	if err != nil {
		t.Fatal(err)
	}
	second, err := kernel.ResolveBlobStore(ctx, secondPool.ID)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name    string
		retry   bool
		unknown domain.PoolID
	}{
		{name: "first_claim"},
		{name: "pending_retry", retry: true},
		{name: "first_claim_unbackfilled_current", unknown: firstPool.ID},
		{name: "first_claim_unbackfilled_peer", unknown: secondPool.ID},
		{name: "pending_retry_unbackfilled_current", retry: true, unknown: firstPool.ID},
		{name: "pending_retry_unbackfilled_peer", retry: true, unknown: secondPool.ID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			payload := "shared legacy object for " + t.Name()
			digest, err := first.Put(ctx, strings.NewReader(payload))
			if err != nil {
				t.Fatal(err)
			}
			original := attachLegacyAsset(t, store, firstRepo, digest)
			if err := store.DeleteAssetByPath(ctx, firstRepo.ID, digest.SHA256); err != nil {
				t.Fatal(err)
			}
			if tc.retry {
				unavailable := errors.New("injected storage failure")
				collected, err := store.CollectBlob(ctx, original, func(_ context.Context, key string) error {
					if key != digest.SHA256 {
						t.Errorf("physical key = %q, want %q", key, digest.SHA256)
					}
					return unavailable
				})
				if collected || !errors.Is(err, unavailable) {
					t.Fatalf("creating retry: collected=%t err=%v", collected, err)
				}
				makeBlobDue(t, store, original.ID)
			}

			survivor := attachLegacyAsset(t, store, secondRepo, digest)
			assertDownload := func() {
				t.Helper()
				_, body, err := kernel.GetAsset(ctx, secondRepo, digest.SHA256)
				if err != nil {
					t.Fatal(err)
				}
				defer body.Close()
				got, err := io.ReadAll(body)
				if err != nil || string(got) != payload {
					t.Fatalf("surviving download: got %q, error %v", got, err)
				}
			}
			remove := func(ctx context.Context, key string) error {
				t.Errorf("GC attempted to delete shared or unidentified key %q", key)
				return first.Delete(ctx, key)
			}
			if !tc.unknown.IsZero() {
				// Reproduce the default of migration 0027 before the application
				// has backfilled this real, encrypted pool.
				if _, err := store.pool.Exec(ctx, "UPDATE storage_pools SET backend_identity='' WHERE id=$1", tc.unknown); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if _, err := store.pool.Exec(context.Background(), "UPDATE storage_pools SET backend_identity=$2 WHERE id=$1", tc.unknown, identity); err != nil {
						t.Error(err)
					}
				})
				if collected, err := store.CollectBlob(ctx, original, remove); collected || err != nil {
					t.Fatalf("unknown backend: collected=%t err=%v", collected, err)
				}
				var deferred bool
				if err := store.pool.QueryRow(ctx, `SELECT owner_pid IS NULL AND retry_after > now()
					FROM pending_blob_deletes WHERE id=$1`, original.ID).Scan(&deferred); err != nil || !deferred {
					t.Fatalf("pending deletion was not deferred: %t %v", deferred, err)
				}
				assertDownload()
				if err := store.Migrate(ctx); err != nil {
					t.Fatal(err)
				}
				if backfilled := assertEncryptedBackendIdentity(t, store, tc.unknown); backfilled != identity {
					t.Fatal("backfill changed the backend fingerprint")
				}
				makeBlobDue(t, store, original.ID)
			}

			if collected, err := store.CollectBlob(ctx, original, remove); !collected || err != nil {
				t.Fatalf("shared backend: collected=%t err=%v", collected, err)
			}
			var remaining bool
			if err := store.pool.QueryRow(ctx, `SELECT EXISTS (SELECT FROM blobs WHERE id=$1)
				OR EXISTS (SELECT FROM pending_blob_deletes WHERE id=$1)`, original.ID).Scan(&remaining); err != nil || remaining {
				t.Fatalf("original metadata survived GC: %t %v", remaining, err)
			}
			assertDownload()

			if err := store.DeleteAssetByPath(ctx, secondRepo.ID, digest.SHA256); err != nil {
				t.Fatal(err)
			}
			if collected, err := store.CollectBlob(ctx, survivor, second.Delete); !collected || err != nil {
				t.Fatalf("last pool should reclaim the physical object: collected=%t err=%v", collected, err)
			}
			if exists, err := first.Exists(ctx, digest.SHA256); exists || err != nil {
				t.Fatalf("physical object after last deletion: exists=%t err=%v", exists, err)
			}
		})
	}
}

func sharedBackendRepository(t *testing.T, store *Store, driver string, config any) (domain.StoragePool, domain.Repository) {
	t.Helper()
	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	name := domain.NewRepoID().String()
	pool, err := store.CreatePool(ctx, domain.StoragePool{Name: name, Driver: driver, Config: raw})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, query := range []string{
			"DELETE FROM blobs WHERE pool_id=$1",
			"DELETE FROM pending_blob_deletes WHERE pool_id=$1",
			"DELETE FROM storage_pools WHERE id=$1",
		} {
			if _, err := store.pool.Exec(context.Background(), query, pool.ID); err != nil {
				t.Error(err)
			}
		}
	})
	repo, err := store.CreateRepository(ctx, domain.Repository{
		Name: name, PoolID: pool.ID, Type: domain.RepoTypeHosted, Format: "fixture", Online: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.DeleteRepository(context.Background(), repo.ID); err != nil {
			t.Error(err)
		}
	})
	return pool, repo
}

func assertEncryptedBackendIdentity(t *testing.T, store *Store, pool domain.PoolID) string {
	t.Helper()
	var identity, configType string
	err := store.pool.QueryRow(t.Context(), "SELECT backend_identity, jsonb_typeof(config) FROM storage_pools WHERE id=$1", pool).
		Scan(&identity, &configType)
	if err != nil || len(identity) != 64 || configType != "string" {
		t.Fatalf("expected encrypted pool config and a SHA-256 fingerprint: length=%d jsonType=%q err=%v", len(identity), configType, err)
	}
	return identity
}

func attachLegacyAsset(t *testing.T, store *Store, repo domain.Repository, digest spi.BlobDigest) domain.Blob {
	t.Helper()
	ctx := t.Context()
	blob, err := store.UpsertBlob(ctx, domain.Blob{
		PoolID: repo.PoolID, SHA256: digest.SHA256, SHA512: digest.SHA512,
		SHA1: digest.SHA1, MD5: digest.MD5, SizeBytes: digest.SizeBytes,
	})
	if err != nil || blob.StorageKey != "" {
		t.Fatalf("register legacy digest: key=%q err=%v", blob.StorageKey, err)
	}
	if _, err := store.UpsertAsset(ctx, domain.Asset{RepoID: repo.ID, BlobID: blob.ID, Path: digest.SHA256,
		SHA256: digest.SHA256, SHA512: digest.SHA512, SHA1: digest.SHA1, MD5: digest.MD5, SizeBytes: digest.SizeBytes}); err != nil {
		t.Fatal(err)
	}
	return blob
}
