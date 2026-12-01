package fs

import (
	"bytes"
	"context"
	"crypto/sha512"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/spi"
)

func TestFSBlobStorePutOpenDeduplicate(t *testing.T) {
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatalf("new fs store: %v", err)
	}

	payload := []byte("hello arka content-addressed blob")
	d1, err := store.Put(context.Background(), bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("put 1: %v", err)
	}
	if d1.SizeBytes != int64(len(payload)) || len(d1.SHA256) != 64 || len(d1.SHA1) != 40 || len(d1.MD5) != 32 {
		t.Fatalf("unexpected digest: %+v", d1)
	}

	if want := fmt.Sprintf("%x", sha512.Sum512(payload)); d1.SHA512 != want {
		t.Fatalf("sha512 = %q, want %q", d1.SHA512, want)
	}

	// Deduplicated second write returns identical digest cleanly.
	d2, err := store.Put(context.Background(), bytes.NewReader(payload))
	if err != nil || d2.SHA256 != d1.SHA256 {
		t.Fatalf("put 2 mismatch: %+v, %v", d2, err)
	}

	rc, err := store.Open(context.Background(), d1.SHA256)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer rc.Close()
	got, _ := io.ReadAll(rc)
	if !bytes.Equal(got, payload) {
		t.Fatalf("read back mismatch: got %q", got)
	}
}

func TestOpenRange(t *testing.T) {
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	digest, err := store.Put(ctx, bytes.NewBufferString("0123456789"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		start, end int64
		want       string
	}{
		{0, 0, "0"},
		{3, 6, "3456"},
		{8, 9, "89"},
	} {
		rc, err := store.OpenRange(ctx, digest.SHA256, tt.start, tt.end)
		if err != nil {
			t.Fatal(err)
		}
		got, readErr := io.ReadAll(rc)
		closeErr := rc.Close()
		if readErr != nil || closeErr != nil || string(got) != tt.want {
			t.Fatalf("range %d-%d = %q, read error = %v, close error = %v", tt.start, tt.end, got, readErr, closeErr)
		}
	}
	if rc, err := store.OpenRange(ctx, digest.SHA256, 4, 3); err == nil {
		rc.Close()
		t.Fatal("expected reversed range to fail")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := store.OpenRange(cancelled, digest.SHA256, 0, 0); err != context.Canceled {
		t.Fatalf("cancelled range error = %v", err)
	}
}

func TestFSWalkGenerationObjectsThroughSymlinkRoot(t *testing.T) {
	realRoot := filepath.Join(t.TempDir(), "real-blobs")
	if err := os.MkdirAll(realRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	linkRoot := filepath.Join(t.TempDir(), "link-blobs")
	if err := os.Symlink(realRoot, linkRoot); err != nil {
		t.Fatal(err)
	}
	store, err := New(linkRoot)
	if err != nil {
		t.Fatalf("new fs store via symlink: %v", err)
	}
	var genKey string
	if _, err := store.PutWithKey(t.Context(), bytes.NewReader([]byte("orphan-gen")), func(d spi.BlobDigest) (string, error) {
		genKey = d.SHA256 + "0123456789abcdef0123456789abcdef"
		return genKey, nil
	}); err != nil {
		t.Fatalf("put generation object: %v", err)
	}
	var found []string
	err = store.WalkGenerationObjects(t.Context(), time.Now().Add(time.Minute), func(obj spi.GenerationObject) error {
		found = append(found, obj.Key)
		return nil
	})
	if err != nil {
		t.Fatalf("walk generation objects: %v", err)
	}
	if len(found) != 1 || found[0] != genKey {
		t.Fatalf("expected symlinked root walk to find %q, got %v", genKey, found)
	}
}
