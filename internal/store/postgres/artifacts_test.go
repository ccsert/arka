package postgres

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

func TestTouchProxyAssetCacheMatchesObservedVersion(t *testing.T) {
	dsn := os.Getenv("ARKA_TEST_USAGE_DATABASE_URL")
	if dsn == "" {
		dsn = os.Getenv("ARKA_E2E_DATABASE_URL")
		if dsn == "" {
			t.Skip("set ARKA_TEST_USAGE_DATABASE_URL or ARKA_E2E_DATABASE_URL to an isolated PostgreSQL database")
		}
		t.Setenv("ARKA_TEST_USAGE_DATABASE_URL", dsn)
	}
	s, repo, input := usageFixture(t)
	ctx := t.Context()
	peer, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(peer.Close)

	oldTime := time.Now().UTC().Truncate(time.Microsecond).Add(-2 * time.Hour)
	input.Path = "cache"
	input.UpstreamSourceURLHash = "original-source"
	input.UpstreamETag, input.CachedAt, input.Origin = `"original"`, &oldTime, "proxy_cache"
	original, err := s.UpsertAsset(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if err := peer.RecordAssetDownload(ctx, original.ID); err != nil {
		t.Fatal(err)
	}
	refreshedAt := oldTime.Add(time.Hour)
	refreshed, touched, err := s.TouchProxyAssetCache(ctx, original, refreshedAt, "")
	if err != nil || !touched || refreshed.CachedAt == nil || !refreshed.CachedAt.Equal(refreshedAt) ||
		refreshed.UpstreamETag != original.UpstreamETag || !refreshed.UpdatedAt.Equal(original.UpdatedAt) ||
		refreshed.BlobID != original.BlobID || refreshed.UpstreamSourceURLHash != input.UpstreamSourceURLHash || refreshed.DownloadCount != 1 || refreshed.LastDownloadedAt == nil {
		t.Fatalf("refresh should only change cache metadata: touched = %v, asset = %+v, err = %v", touched, refreshed, err)
	}
	current, touched, err := s.TouchProxyAssetCache(ctx, refreshed, oldTime, `"updated"`)
	if err != nil || !touched || current.CachedAt == nil || !current.CachedAt.Equal(refreshedAt) || current.UpstreamETag != `"updated"` {
		t.Fatalf("refresh should update ETag and preserve timestamp monotonicity: touched = %v, asset = %+v, err = %v", touched, current, err)
	}

	newBlob, err := s.UpsertBlob(ctx, domain.Blob{PoolID: repo.PoolID, SHA256: "replacement"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		if _, err := s.pool.Exec(ctx, "DELETE FROM assets WHERE repo_id=$1 AND blob_id=$2", repo.ID, newBlob.ID); err != nil {
			t.Error(err)
		}
		if _, err := s.pool.Exec(ctx, "DELETE FROM blobs WHERE id=$1", newBlob.ID); err != nil {
			t.Error(err)
		}
	})

	assertMiss := func(observed domain.Asset) {
		t.Helper()
		if _, touched, err := s.TouchProxyAssetCache(ctx, observed, time.Now(), `"stale"`); err != nil || touched {
			t.Fatalf("stale 304 touched a different version: touched = %v, err = %v", touched, err)
		}
	}
	assertMiss(refreshed) // ETag changed with the same blob and cache timestamp.

	differentSource := current
	differentSource.UpstreamSourceURLHash = "different-source"
	differentSource, err = peer.UpsertAsset(ctx, differentSource)
	if err != nil || differentSource.UpstreamSourceURLHash != "different-source" {
		t.Fatalf("updated source did not round-trip: asset = %+v, err = %v", differentSource, err)
	}
	assertMiss(current) // Source changed with the same blob, ETag and timestamp.

	replacementAt := refreshedAt.Add(time.Minute)
	replacement := differentSource
	replacement.CachedAt = &replacementAt
	replacement, err = peer.UpsertAsset(ctx, replacement)
	if err != nil {
		t.Fatal(err)
	}
	assertMiss(differentSource) // A new 200 had the same ETag and bytes.

	withNewBlob := replacement
	withNewBlob.BlobID = newBlob.ID
	withNewBlob, err = peer.UpsertAsset(ctx, withNewBlob)
	if err != nil || withNewBlob.ID != original.ID {
		t.Fatalf("replacement should preserve the asset ID: asset = %+v, err = %v", withNewBlob, err)
	}
	assertMiss(replacement) // Blob changed with the same ETag and cache timestamp.

	if err := peer.DeleteAssetByPath(ctx, repo.ID, input.Path); err != nil {
		t.Fatal(err)
	}
	assertMiss(withNewBlob)
	if _, err := peer.GetAssetByPath(ctx, repo.ID, input.Path); !domain.IsCode(err, domain.ErrCodeNotFound) {
		t.Fatalf("deleted asset reappeared: %v", err)
	}
	recreated := withNewBlob
	recreated.ID = domain.NewAssetID()
	if _, err := peer.UpsertAsset(ctx, recreated); err != nil {
		t.Fatal(err)
	}
	assertMiss(withNewBlob) // Cleanup followed by recreation produced a new ID.
}
