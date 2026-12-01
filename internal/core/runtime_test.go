package core

import (
	"context"
	"errors"
	"strings"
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
