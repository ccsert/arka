package fs

import (
	"bytes"
	"context"
	"io"
	"testing"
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
