package azure

import (
	"context"
	"path"
	"time"

	"github.com/ccsert/arka/internal/spi"
)

func (s *Store) WalkGenerationObjects(ctx context.Context, before time.Time, visit func(spi.GenerationObject) error) error {
	prefix := s.withPrefix("blobs/")
	for marker := ""; ; {
		// Bound each request while allowing the caller to control the full scan.
		pageCtx, cancel := context.WithTimeout(ctx, partTimeout)
		page, err := s.listPage(pageCtx, prefix, marker)
		cancel()
		if err != nil {
			return err
		}
		if page.Segment != nil {
			for _, object := range page.Segment.BlobItems {
				if err := ctx.Err(); err != nil {
					return err
				}
				if object == nil || object.Name == nil || object.Properties == nil {
					continue
				}
				key := path.Base(*object.Name)
				if !spi.IsGenerationKey(key) {
					continue
				}
				name, _ := s.name(key)
				p := object.Properties
				if *object.Name != name || p.LastModified == nil || p.LastModified.IsZero() ||
					!p.LastModified.Before(before) || p.ContentLength == nil || *p.ContentLength < 0 {
					continue
				}
				if err := visit(spi.GenerationObject{Key: key, SizeBytes: *p.ContentLength}); err != nil {
					return err
				}
			}
		}
		next, err := nextMarker(page, marker)
		if err != nil || next == "" {
			return err
		}
		marker = next
	}
}

var _ spi.GenerationObjectInventory = (*Store)(nil)
