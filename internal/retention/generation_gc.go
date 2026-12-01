package retention

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const generationCleanupGrace = time.Hour
const generationLookupBatch = 128

var errGenerationGCLimit = errors.New("generation GC limit reached")

type generationMetadata interface {
	ListPools(context.Context) ([]domain.StoragePool, error)
	TrackedGenerationKeys(context.Context, []string) ([]string, error)
}

func (s *Service) sweepUntrackedGenerations(ctx context.Context, dryRun bool, limit int, res *domain.BlobGCResult) error {
	metadata, ok := s.retention.(generationMetadata)
	if !ok || s.resolveBS == nil || spi.IsPendingBlobGC(ctx) || res.OrphanedBlobs >= int64(limit) {
		return nil
	}
	pools, err := metadata.ListPools(ctx)
	if err != nil {
		return err
	}
	cutoff := s.now().Add(-generationCleanupGrace)
	seen := make(map[string]struct{})
	var failures error
	for _, pool := range pools {
		if err := ctx.Err(); err != nil {
			return errors.Join(failures, err)
		}
		backend, err := s.resolveBS(ctx, pool.ID)
		if err == nil {
			if inventory, ok := backend.(spi.GenerationObjectInventory); ok {
				err = sweepGenerationPool(ctx, metadata, backend, inventory, cutoff, dryRun, limit, seen, res)
			}
		}
		if err != nil {
			failures = errors.Join(failures, fmt.Errorf("sweep generations in pool %s: %w", pool.ID, err))
		}
		if res.OrphanedBlobs >= int64(limit) {
			break
		}
	}
	return failures
}

func sweepGenerationPool(ctx context.Context, metadata generationMetadata, backend spi.BlobStore, inventory spi.GenerationObjectInventory,
	cutoff time.Time, dryRun bool, limit int, seen map[string]struct{}, res *domain.BlobGCResult) error {
	objects := make([]spi.GenerationObject, 0, generationLookupBatch)
	var failures error
	flush := func() error {
		if len(objects) == 0 {
			return nil
		}
		keys := make([]string, len(objects))
		for i, object := range objects {
			keys[i] = object.Key
		}
		tracked, err := metadata.TrackedGenerationKeys(ctx, keys)
		if err != nil {
			return err
		}
		live := make(map[string]struct{}, len(tracked))
		for _, key := range tracked {
			live[key] = struct{}{}
		}
		for _, object := range objects {
			if _, ok := live[object.Key]; ok {
				continue
			}
			// The intent must predate a physical write and is committed atomically
			// into the live row. An already-visible untracked key cannot be adopted.
			res.OrphanedBlobs++
			if dryRun {
				res.ReclaimedBytes += object.SizeBytes
			} else {
				if err := deleteBlobObject(ctx, backend, object.Key); err != nil {
					failures = errors.Join(failures, fmt.Errorf("delete generation %s: %w", object.Key, err))
				} else {
					res.DeletedBlobs++
					res.ReclaimedBytes += object.SizeBytes
				}
			}
			if res.OrphanedBlobs >= int64(limit) {
				return errGenerationGCLimit
			}
		}
		objects = objects[:0]
		return nil
	}
	err := inventory.WalkGenerationObjects(ctx, cutoff, func(object spi.GenerationObject) error {
		if !spi.IsGenerationKey(object.Key) {
			return nil
		}
		if _, dup := seen[object.Key]; dup {
			return nil
		}
		seen[object.Key] = struct{}{}
		objects = append(objects, object)
		if len(objects) == cap(objects) {
			return flush()
		}
		return nil
	})
	if err == nil {
		err = flush()
	}
	if errors.Is(err, errGenerationGCLimit) {
		err = nil
	}
	return errors.Join(failures, err)
}

func deleteBlobObject(ctx context.Context, backend spi.BlobStore, key string) error {
	err := backend.Delete(ctx, key)
	if err != nil && !errors.Is(err, fs.ErrNotExist) && !domain.IsCode(err, domain.ErrCodeNotFound) {
		return domain.StorageError("delete unreferenced blob bytes", err)
	}
	return nil
}
