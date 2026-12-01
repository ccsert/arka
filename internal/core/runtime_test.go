package core

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type disappearingBlobStore struct {
	*runtimeBlobStore
	exists bool
}

func (s *disappearingBlobStore) Exists(context.Context, string) (bool, error) {
	return s.exists, nil
}

func TestPutAssetRejectsBlobRemovedAfterDeduplication(t *testing.T) {
	k, store, blob, repo := newV02Runtime()
	repo.Type = domain.RepoTypeHosted
	backend := &disappearingBlobStore{runtimeBlobStore: blob}
	k.poolCache[repo.PoolID] = k.cacheBlobStore(backend, k.poolCache[repo.PoolID].updatedAt)
	req := spi.PutAssetRequest{Repository: repo, RelPath: "object", Body: strings.NewReader("content")}

	// Put returned a digest after deduplication, but GC deleted that generation
	// before the publisher registered it.
	if _, err := k.PutAsset(t.Context(), req); !domain.IsCode(err, domain.ErrCodeConflict) {
		t.Fatalf("publication should be retryable, got %v", err)
	}
	if len(store.assets) != 0 || len(store.audit) != 0 {
		t.Fatalf("missing bytes must produce no asset or publication event")
	}

	backend.exists = true
	req.Body = strings.NewReader("content")
	if _, err := k.PutAsset(t.Context(), req); err != nil {
		t.Fatalf("retry after a successful physical put: %v", err)
	}
}

type rejectedLeaseRenewal struct {
	spi.BlobWriteStore
	renewed domain.BlobID
	err     error
}

func (r *rejectedLeaseRenewal) RenewBlobWriteLease(_ context.Context, id domain.BlobID) error {
	r.renewed = id
	return r.err
}

func TestRenewBlobWriteLeaseStopsOnLostLease(t *testing.T) {
	id := domain.NewBlobID()
	lost := domain.Conflict("blob write lease expired")
	renewal := &rejectedLeaseRenewal{err: lost}
	ticks := make(chan time.Time, 1)
	ticks <- time.Now()
	if err := renewBlobWriteLease(t.Context(), renewal, id, ticks); !errors.Is(err, lost) || renewal.renewed != id {
		t.Fatalf("renewal should report the lost lease for %s: renewed=%s err=%v", id, renewal.renewed, err)
	}
}

type shutdownBlobWriter struct {
	spi.Store
	started  chan struct{}
	canceled chan struct{}
	release  chan struct{}
}

func (s shutdownBlobWriter) PrepareBlobWrite(_ context.Context, blob domain.Blob, _ *domain.Blob) (domain.Blob, error) {
	return blob, nil
}
func (s shutdownBlobWriter) CommitBlobWrite(context.Context, domain.Blob, *domain.Blob) (domain.Blob, error) {
	panic("canceled write must not commit")
}
func (s shutdownBlobWriter) ConfirmUnpublishedBlobWrite(context.Context, domain.BlobID) error {
	return nil
}
func (s shutdownBlobWriter) RenewBlobWriteLease(ctx context.Context, _ domain.BlobID) error {
	close(s.started)
	<-ctx.Done()
	close(s.canceled)
	<-s.release
	return ctx.Err()
}

type shutdownBlobBackend struct{ spi.BlobStore }

func (shutdownBlobBackend) PutWithKey(ctx context.Context, _ io.Reader, prepare func(spi.BlobDigest) (string, error)) (spi.BlobDigest, error) {
	digest := spi.BlobDigest{SHA256: strings.Repeat("a", 64)}
	if _, err := prepare(digest); err != nil {
		return digest, err
	}
	<-ctx.Done()
	return digest, ctx.Err()
}

func TestKernelShutdownCancelsAndWaitsForBlobRenewal(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	writer := shutdownBlobWriter{started: make(chan struct{}), canceled: make(chan struct{}), release: make(chan struct{})}
	release := sync.OnceFunc(func() { close(writer.release) })
	defer release()
	k := NewKernel(KernelOptions{Store: writer, BlobWriteRenewInterval: time.Millisecond})
	upload := make(chan error, 1)
	go func() { _, err := k.putAssetBlob(ctx, shutdownBlobBackend{}, spi.PutAssetRequest{}); upload <- err }()
	select {
	case <-writer.started:
	case <-ctx.Done():
		t.Fatal("renewal never started")
	}

	shutdownCtx, stopShutdown := context.WithTimeout(ctx, 100*time.Millisecond)
	defer stopShutdown()
	stopped := make(chan error, 1)
	go func() { stopped <- k.Shutdown(shutdownCtx) }()
	select {
	case <-writer.canceled:
	case <-ctx.Done():
		t.Fatal("shutdown did not cancel renewal")
	}
	if err := <-stopped; !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("shutdown returned before renewal exited: %v", err)
	}
	release()
	if err := k.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-upload; !errors.Is(err, context.Canceled) {
		t.Fatalf("upload was not canceled: %v", err)
	}
}
