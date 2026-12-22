package core

import (
	"context"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

// OverviewStats uses global physical accounting only for unrestricted admins.
// Member totals are derived from readable assets, never from a global counter.
func (k *Kernel) OverviewStats(ctx context.Context, actor domain.Principal) (spi.OverviewStats, error) {
	if !actor.Authenticated {
		return spi.OverviewStats{}, domain.Unauthorized("authentication required")
	}
	if auth.RequireAdmin(actor) == nil && actor.PublishRepoID.IsZero() {
		return k.store.OverviewStats(ctx)
	}
	store, ok := k.store.(spi.ScopedOverviewStore)
	if !ok {
		return spi.OverviewStats{}, domain.InvalidState("scoped overview is unavailable")
	}
	var out spi.OverviewStats
	err := k.withReadSnapshot(ctx, func(ctx context.Context) error {
		repos, err := k.directoryCandidates(ctx, spi.RepositoryDirectoryFilters{})
		if err != nil {
			return err
		}
		access, err := k.catalogAccess(ctx, actor, repos, "")
		if err != nil {
			return err
		}
		var whole []domain.RepoID
		var scoped []spi.AssetSearchScope
		for _, scope := range access.scopes {
			if access.byID[scope.Repository].unscoped {
				whole = append(whole, scope.Repository)
			} else {
				scoped = append(scoped, scope)
			}
		}
		out, err = store.ScopedOverviewStats(ctx, whole, scoped, func(id domain.RepoID, path string) bool {
			return access.allowed(k, id, path)
		})
		return err
	})
	return out, err
}

func (k *Kernel) directoryCandidates(ctx context.Context, f spi.RepositoryDirectoryFilters) ([]domain.Repository, error) {
	if store, ok := k.store.(spi.RepositoryDirectoryStore); ok {
		return store.ListRepositoryDirectoryCandidates(ctx, f)
	}
	return k.store.ListRepositories(ctx, f.Format, f.Type)
}
