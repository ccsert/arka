package s3

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func TestLiveVerifiedCopyRequiresFullDigestEvenWhenETagMatches(t *testing.T) {
	endpoint := os.Getenv("ARKA_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("set ARKA_TEST_S3_ENDPOINT for a real RustFS server")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	id := fmt.Sprint(time.Now().UnixNano())
	newBucket := func(bucket string) *Store {
		cfg := Config{Endpoint: endpoint, Bucket: bucket, PathStyle: true,
			AccessKey: os.Getenv("ARKA_TEST_S3_ACCESS_KEY"), SecretKey: os.Getenv("ARKA_TEST_S3_SECRET_KEY")}
		if cfg.AccessKey == "" {
			cfg.AccessKey, cfg.SecretKey = "arka-rustfs", "arka-rustfs-dev-password"
		}
		s, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.EnsureBucket(ctx); err != nil {
			t.Fatal(err)
		}
		return s
	}
	src := newBucket("arka-test-copy-src-" + id)
	dst := newBucket("arka-test-copy-dst-" + id)
	const staged = "the storage object has these bytes"
	d, err := src.Put(ctx, strings.NewReader(staged))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = src.Delete(context.Background(), d.SHA256) })
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Repeat("x", len(staged)))))
	key := hash + strings.Repeat("3", 32)
	t.Cleanup(func() { _ = dst.Delete(context.Background(), key) })
	_, err = dst.CopyVerifiedMigrationBlob(ctx, spi.MigrationObjectCopy{Bucket: src.cfg.Bucket, Key: blobKey(d.SHA256),
		ETag: fmt.Sprintf(`"%x"`, md5.Sum([]byte(staged))), SHA256: hash, Size: int64(len(staged))}, key)
	if !domain.IsCode(err, domain.ErrCodeChecksumMismatch) {
		t.Fatalf("matching ETag must not pass the inventory byte check: %v", err)
	}
	if present, err := dst.Exists(ctx, key); err != nil || !present {
		t.Fatalf("test did not reach post-copy integrity check: %t, %v", present, err)
	}
}
