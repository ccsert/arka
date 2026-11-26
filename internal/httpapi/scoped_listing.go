package httpapi

import (
	"context"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
)

func (s *Server) visibleRepositoryStats(ctx context.Context, repo domain.Repository) (int64, int64, error) {
	check, err := s.kernel.Auth().RepositoryAccess(ctx, auth.PrincipalFrom(ctx), repo, domain.PermRead)
	if err != nil {
		return 0, 0, err
	}
	if !check(auth.ResourceScope{}) {
		return 0, 0, nil
	}
	return s.kernel.Store().RepositoryStats(ctx, repo.ID)
}

// Apply pagination after scope filtering so both the page and total describe visible records.
func scopedPage[T any](limit, offset int, fullAccess bool, read func(int, int) ([]T, int64, error), allowed func(T) bool) ([]T, int64, error) {
	if fullAccess {
		return read(limit, offset)
	}
	if limit <= 0 {
		limit = 50
	}
	const batchSize = 200
	result := make([]T, 0, limit)
	var visible int64
	for at := 0; ; at += batchSize {
		items, total, err := read(batchSize, at)
		if err != nil {
			return nil, 0, err
		}
		for _, item := range items {
			if allowed(item) {
				if visible >= int64(offset) && len(result) < limit {
					result = append(result, item)
				}
				visible++
			}
		}
		if len(items) < batchSize || int64(at+len(items)) >= total {
			return result, visible, nil
		}
	}
}
