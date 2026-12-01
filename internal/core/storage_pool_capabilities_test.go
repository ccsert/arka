package core

import (
	"encoding/json"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/internal/storage/azure"
	fsstore "github.com/ccsert/arka/internal/storage/fs"
	s3store "github.com/ccsert/arka/internal/storage/s3"
)

func TestStoragePoolCapabilitiesMatchConfiguredBackend(t *testing.T) {
	registry := spi.NewBlobStoreRegistry()
	registry.MustRegister("fs", fsstore.Factory)
	registry.MustRegister("s3", s3store.Factory)
	registry.MustRegister("azure_blob", azure.Factory)

	for _, tt := range []struct {
		name, driver string
		config       poolConfig
	}{
		{"filesystem", "fs", poolConfig{RootDir: t.TempDir()}},
		{"S3", "s3", poolConfig{AuthMode: "static", Endpoint: "http://127.0.0.1:1", Bucket: "test",
			AccessKey: "example-access-key", SecretKey: "example-secret-key", AutoCreateBucket: new(false)}},
		{"Azure shared key", "azure_blob", poolConfig{AccountName: "arkatest", Container: "test",
			AuthMode: "shared_key", AccountKey: "YXJrYXRlc3Q="}},
		{"Azure SAS", "azure_blob", poolConfig{AccountName: "arkatest", Container: "test",
			AuthMode: "sas", SASToken: "sig=example"}},
		{"Azure default credential", "azure_blob", poolConfig{AccountName: "arkatest", Container: "test",
			AuthMode: "default_credential"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			raw, err := json.Marshal(tt.config)
			if err != nil {
				t.Fatal(err)
			}
			bs, err := registry.Build(t.Context(), tt.driver, raw)
			if err != nil {
				t.Fatal(err)
			}
			_, staging := bs.(spi.StagingStore)
			_, cleanup := bs.(spi.GenerationObjectInventory)
			_, presign := bs.(spi.PresignableBlobStore)
			want := StoragePoolCapabilities{UploadStaging: staging, GenerationCleanup: cleanup, PresignedDownload: presign}

			view, err := poolViewWithUsage(domain.StoragePool{Driver: tt.driver, Config: raw}, domain.StoragePoolUsage{})
			if err != nil {
				t.Fatal(err)
			}
			if view.Capabilities != want {
				t.Fatalf("capabilities = %+v, want %+v", view.Capabilities, want)
			}
		})
	}
}
