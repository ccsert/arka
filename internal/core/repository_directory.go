package core

import (
	"context"
	"slices"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func repositoryIDs(repos []domain.Repository) []domain.RepoID {
	ids := make([]domain.RepoID, len(repos))
	for i, r := range repos {
		ids[i] = r.ID
	}
	return ids
}

func (k *Kernel) directoryContext(ctx context.Context, actor domain.Principal, repos []domain.Repository) (context.Context, error) {
	if !actor.Authenticated || actor.Role == domain.RoleAdmin || actor.UserID.IsZero() || len(repos) == 0 {
		return ctx, nil
	}
	if batch, ok := k.store.(interface {
		WithEffectiveRepoGrants(context.Context, domain.UserID, []domain.RepoID) (context.Context, error)
	}); ok {
		return batch.WithEffectiveRepoGrants(ctx, actor.UserID, repositoryIDs(repos))
	}
	return ctx, nil
}

func (k *Kernel) batchRepositoryStats(ctx context.Context, ids []domain.RepoID) (map[domain.RepoID]spi.OverviewStats, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if batch, ok := k.store.(interface {
		RepositoryStatsBatch(context.Context, []domain.RepoID) (map[domain.RepoID]spi.OverviewStats, error)
	}); ok {
		return batch.RepositoryStatsBatch(ctx, ids)
	}
	stats := make(map[domain.RepoID]spi.OverviewStats, len(ids))
	for _, id := range ids {
		n, b, err := k.store.RepositoryStats(ctx, id)
		if err != nil {
			return nil, err
		}
		stats[id] = spi.OverviewStats{Assets: n, TotalBytes: b}
	}
	return stats, nil
}

func (k *Kernel) ListRepositoriesWithStats(ctx context.Context, actor domain.Principal, format, kind string) ([]domain.Repository, map[domain.RepoID]spi.OverviewStats, error) {
	var repos []domain.Repository
	var stats map[domain.RepoID]spi.OverviewStats
	err := k.withReadSnapshot(ctx, func(ctx context.Context) error {
		var err error
		repos, stats, err = k.repositoryDirectory(ctx, actor, format, kind, true)
		return err
	})
	return repos, stats, err
}

func (k *Kernel) repositoryDirectory(ctx context.Context, actor domain.Principal, format, kind string, withStats bool) ([]domain.Repository, map[domain.RepoID]spi.OverviewStats, error) {
	all, err := k.store.ListRepositories(ctx, format, kind)
	if err != nil {
		return nil, nil, err
	}
	ctx, err = k.directoryContext(ctx, actor, all)
	if err != nil {
		return nil, nil, err
	}
	caps, err := k.Capabilities(ctx, actor)
	if err != nil {
		return nil, nil, err
	}
	admin := actor.Authenticated && actor.Role == domain.RoleAdmin
	visible := make([]domain.Repository, 0, len(all))
	var full []domain.RepoID
	for _, repo := range all {
		repo.AllowedActions, err = k.repoActions(ctx, actor, repo, slices.Contains(caps, domain.CapRepoAdmin))
		if err != nil {
			return nil, nil, err
		}
		if admin && !withStats {
			visible = append(visible, repo)
			continue
		}
		check, err := k.auth.RepositoryAccess(ctx, actor, repo, domain.PermRead)
		if err != nil {
			if !repo.Online && slices.Contains(repo.AllowedActions, "admin") {
				visible = append(visible, repo)
				continue
			}
			if !admin && (!repo.Online || domain.IsCode(err, domain.ErrCodeUnauthorized) || domain.IsCode(err, domain.ErrCodeForbidden)) {
				continue
			}
			return nil, nil, err
		}
		if check(auth.ResourceScope{RepoDiscoveryOnly: true}) || slices.Contains(repo.AllowedActions, "admin") {
			visible = append(visible, repo)
			if withStats && check(auth.ResourceScope{}) {
				full = append(full, repo.ID)
			}
		}
	}
	stats, err := k.batchRepositoryStats(ctx, full)
	return visible, stats, err
}

func (k *Kernel) withReadSnapshot(ctx context.Context, read func(context.Context) error) error {
	if snapshots, ok := k.store.(interface {
		WithReadSnapshot(context.Context, func(context.Context) error) error
	}); ok {
		return snapshots.WithReadSnapshot(ctx, read)
	}
	return read(ctx)
}

func (k *Kernel) RepositoryActions(ctx context.Context, p domain.Principal, r domain.Repository) ([]string, error) {
	caps, err := k.Capabilities(ctx, p)
	if err != nil {
		return nil, err
	}
	return k.repoActions(ctx, p, r, slices.Contains(caps, domain.CapRepoAdmin))
}
func (k *Kernel) repoActions(ctx context.Context, p domain.Principal, r domain.Repository, platformAdmin bool) ([]string, error) {
	var actions []string

	for _, perm := range []domain.Permission{domain.PermRead, domain.PermWrite, domain.PermAdmin} {
		if perm == domain.PermAdmin {
			r.Online = true
			if platformAdmin {
				actions = append(actions, string(perm))
				continue
			}
		}
		if !r.Online || perm == domain.PermWrite && (r.Type != domain.RepoTypeHosted || r.CheckWrite() != nil) {
			continue
		}
		scope := auth.ResourceScope{RepoDiscoveryOnly: perm == domain.PermRead, DeferWriteToPutAsset: perm == domain.PermWrite}
		err := k.auth.AuthorizeRepositoryScope(ctx, p, r, perm, scope)
		if err == nil {
			actions = append(actions, string(perm))
			continue
		}
		if !(domain.IsCode(err, domain.ErrCodeForbidden) || domain.IsCode(err, domain.ErrCodeUnauthorized)) {
			return nil, err
		}
	}

	return actions, nil
}
