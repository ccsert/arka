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

type RepositoryDirectoryFilters struct {
	Format, Type, Query, Access string
	IDs                         []domain.RepoID
}

// RepositoryDirectoryStore reads only the metadata needed to authorize
// candidates. It loads full repository details in the supplied page order.
type RepositoryDirectoryStore interface {
	ListRepositoryDirectoryCandidates(context.Context, RepositoryDirectoryFilters) ([]domain.Repository, error)
	ListRepositoryDirectoryDetails(context.Context, []domain.RepoID) ([]domain.Repository, error)
}

// ScopedOverviewStore must apply allow to every candidate in scoped repositories.
// An empty Paths hint never grants unrestricted access.
type ScopedOverviewStore interface {
	ScopedOverviewStats(ctx context.Context, whole []domain.RepoID, scoped []AssetSearchScope, allow func(domain.RepoID, string) bool) (OverviewStats, error)
}
