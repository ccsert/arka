package core

import (
	"context"
	"strings"
	"testing"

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
