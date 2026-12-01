package spi

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
)

// RepositoryDirectorySorter orders visible IDs using persisted counters. The
// counters of repositories outside readableUsage must be masked during sorting.
type RepositoryDirectorySorter interface {
	SortRepositoryDirectory(ctx context.Context, visible, readableUsage []domain.RepoID, sort string, descending bool, limit, offset int) ([]domain.RepoID, error)
}
