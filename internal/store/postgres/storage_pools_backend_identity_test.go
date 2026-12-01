package postgres

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestStoragePoolBackendIdentityIgnoresCredentials(t *testing.T) {
	for _, tc := range []struct {
		driver, base, equivalent, distinct, unknown string
	}{
		{
			driver:     "s3",
			base:       `{"endpoint":"https://S3.example.test:443/base/","bucket":"blobs","accessKey":"first","secretKey":"first-secret","pathStyle":true}`,
			equivalent: `{"endpoint":"https://s3.example.test/base","bucket":"blobs","region":"us-east-2","accessKey":"second","secretKey":"second-secret"}`,
			distinct:   `{"endpoint":"https://s3.example.test/base-other","bucket":"blobs"}`,
			unknown:    `{"endpoint":"https://s3.example.test/base?token=secret","bucket":"blobs"}`,
		},
		{
			driver:     "azure_blob",
			base:       `{"accountName":"example","container":"blobs","prefix":"versions/","authMode":"shared_key","accountKey":"first-secret"}`,
			equivalent: `{"accountName":"example","endpoint":"https://EXAMPLE.blob.core.windows.net:443/","container":"blobs","prefix":"versions","authMode":"sas","sasToken":"sig=second-secret"}`,
			distinct:   `{"accountName":"example","container":"blobs","prefix":"Versions"}`,
			unknown:    `{"accountName":"example","endpoint":"https://example.blob.core.windows.net/?sig=secret","container":"blobs"}`,
		},
	} {
		t.Run(tc.driver, func(t *testing.T) {
			base := storagePoolBackendIdentity(tc.driver, json.RawMessage(tc.base))
			if base == "" || storagePoolBackendIdentity(tc.driver, json.RawMessage(tc.equivalent)) != base {
				t.Fatal("expected the same fingerprint for equivalent backend locations with different credentials")
			}
			if distinct := storagePoolBackendIdentity(tc.driver, json.RawMessage(tc.distinct)); distinct == "" || distinct == base {
				t.Fatal("expected a different fingerprint for distinct backend locations")
			}
			if storagePoolBackendIdentity(tc.driver, json.RawMessage(tc.unknown)) != "" {
				t.Fatal("a credential-bearing endpoint must remain unidentified")
			}
		})
	}
}

func TestLiveBlobBackendIdentityPoolUpdate(t *testing.T) {
	s, repo, _ := usageFixtureForDSN(t, blobTestDSN())
	ctx := t.Context()
	pool, err := s.GetPool(ctx, repo.PoolID)
	if err != nil {
		t.Fatal(err)
	}
	var original string
	if err := s.pool.QueryRow(ctx, "SELECT backend_identity FROM storage_pools WHERE id=$1", pool.ID).Scan(&original); err != nil || original != "" {
		t.Fatalf("empty config: identity=%q err=%v", original, err)
	}

	var prior string
	for _, dir := range []string{"original", "relocated"} {
		pool.Config, err = json.Marshal(struct {
			RootDir string `json:"rootDir"`
		}{RootDir: filepath.Join(t.TempDir(), dir)})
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
