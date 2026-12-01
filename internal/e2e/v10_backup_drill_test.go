package e2e

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/spi"
	s3store "github.com/ccsert/arka/internal/storage/s3"
	"github.com/ccsert/arka/internal/store/postgres"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

const (
	drillSourceDB     = "arka_backup_drill_source"
	drillRestoredDB   = "arka_backup_drill"
	drillSourceBucket = "arka-v10-drill-source"
	drillTargetBucket = "arka-v10-drill-restored"
	drillRepo         = "backup-drill"
	drillAsset        = "fixture.bin"
	drillBytes        = 1 << 20
)

// TestV10BackupDrill is invoked by scripts/backup-drill.sh around pg_dump and pg_restore.
func TestV10BackupDrill(t *testing.T) {
	stage := os.Getenv("ARKA_BACKUP_DRILL_STAGE")
	if stage == "" {
		t.Skip("invoke scripts/backup-drill.sh for the complete drill")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	backup := os.Getenv("ARKA_BACKUP_DRILL_BLOB_FILE")
	switch stage {
	case "seed":
		store := openDrillDB(t, ctx, drillSourceDB)
		mustV10(t, store.Migrate(ctx))
		f := newV10Kernel(t, ctx, store, v10S3Config(drillSourceBucket))
		cli := f.server(t)
		payload := make([]byte, drillBytes)
		_, err := rand.Read(payload)
		mustV10(t, err)
		t.Cleanup(func() {
			if t.Failed() {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				mustV10(t, f.deleteBlob(ctx, sha256Hex(payload)))
			}
		})
		_, err = cli.CreateRepository(ctx, api.CreateRepositoryRequest{Name: drillRepo, Format: "raw", Type: "hosted"})
		mustV10(t, err)
		mustV10(t, cli.UploadAsset(ctx, drillRepo, drillAsset, bytes.NewReader(payload), "application/octet-stream"))
		mustV10(t, v10CheckDownload(ctx, cli, drillRepo, drillAsset, payload))
		key, err := store.LookupBlobObjectKey(ctx, f.pool.ID, sha256Hex(payload))
		mustV10(t, err)
		stream, err := f.blob.Open(ctx, key)
		mustV10(t, err)
		data, err := readDrillBlob(stream)
		mustV10(t, err)
		if !bytes.Equal(data, payload) {
			t.Fatal("source object differs from seeded payload")
		}
		mustV10(t, os.WriteFile(backup, data, 0o600))
		t.Logf("Backed up %d RustFS bytes (SHA-256 %s)", len(data), sha256Hex(data))
	case "restore":
		data, err := os.ReadFile(backup)
		mustV10(t, err)
		store := openDrillDB(t, ctx, drillRestoredDB)
		repo, err := store.GetRepositoryByName(ctx, drillRepo)
		mustV10(t, err)
		asset, err := store.GetAssetByPath(ctx, repo.ID, drillAsset)
		mustV10(t, err)
		pool, err := store.GetPool(ctx, repo.PoolID)
		mustV10(t, err)
		var config s3store.Config
		mustV10(t, json.Unmarshal(pool.Config, &config))
		if pool.Driver != "s3" || config.Bucket != drillSourceBucket ||
			len(data) != drillBytes || asset.SizeBytes != int64(len(data)) || asset.SHA256 != sha256Hex(data) {
			t.Fatal("restored PostgreSQL metadata differs from original pool or archived blob")
		}
		config.Bucket = drillTargetBucket
		target, err := s3store.New(config)
		mustV10(t, err)
		mustV10(t, target.EnsureBucket(ctx))
		exists, err := target.Exists(ctx, asset.ObjectKey())
		mustV10(t, err)
		if exists {
			t.Fatal("drill fixture already exists in the restore bucket")
		}
		digest, err := target.PutWithKey(ctx, bytes.NewReader(data), func(spi.BlobDigest) (string, error) { return asset.ObjectKey(), nil })
		mustV10(t, err)
		stream, err := target.Open(ctx, asset.ObjectKey())
		mustV10(t, err)
		restored, err := readDrillBlob(stream)
		mustV10(t, err)
		if digest.SHA256 != asset.SHA256 || digest.SHA1 != asset.SHA1 || digest.MD5 != asset.MD5 ||
			digest.SizeBytes != asset.SizeBytes || !bytes.Equal(restored, data) {
			t.Fatal("restored RustFS bytes or checksums differ from the backup")
		}
		// Repoint only the scratch database to the restored bucket and serve the restored asset through Arka.
		pool.Config, err = json.Marshal(config)
		mustV10(t, err)
		_, err = store.UpdatePool(ctx, pool)
		mustV10(t, err)
		f := newV10Kernel(t, ctx, store, config)
		user, err := store.GetUserByUsername(ctx, "admin")
		mustV10(t, err)
		token, _, err := f.auth.IssueSessionToken(user)
		mustV10(t, err)
		server := httptest.NewServer(httpapi.NewServer(httpapi.ServerOptions{Kernel: f.kernel}).Handler())
		t.Cleanup(server.Close)
		mustV10(t, v10CheckDownload(ctx, client.New(server.URL, token), drillRepo, drillAsset, data))
		t.Log("Restored Arka repository served the archived bytes")
		t.Logf("Restored and verified %d RustFS bytes, SHA-256 %s, SHA-1 %s, MD5 %s", len(restored), digest.SHA256, digest.SHA1, digest.MD5)
	case "cleanup":
		data, err := os.ReadFile(backup)
		mustV10(t, err)
		db := openDrillDB(t, ctx, drillSourceDB)
		repo, err := db.GetRepositoryByName(ctx, drillRepo)
		mustV10(t, err)
		key, err := db.LookupBlobObjectKey(ctx, repo.PoolID, sha256Hex(data))
		mustV10(t, err)
		for _, bucket := range []string{drillSourceBucket, drillTargetBucket} {
			store, err := s3store.New(v10S3Config(bucket))
			mustV10(t, err)
			mustV10(t, store.Delete(ctx, key))
		}
	default:
		t.Fatalf("unexpected backup drill stage %q", stage)
	}
}

func openDrillDB(t *testing.T, ctx context.Context, name string) *postgres.Store {
	t.Helper()
	dsn, err := url.Parse(os.Getenv("ARKA_BACKUP_DRILL_DATABASE_URL"))
	mustV10(t, err)
	dsn.Path = "/" + name
	dsn.RawPath = ""
	store, err := postgres.Open(ctx, dsn.String())
	mustV10(t, err)
	t.Cleanup(store.Close)
	return store
}

func readDrillBlob(body io.ReadCloser) ([]byte, error) {
	defer body.Close()
	return io.ReadAll(io.LimitReader(body, drillBytes+1))
}
