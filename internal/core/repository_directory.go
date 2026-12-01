package core

import (
	"context"
	"slices"
	"strings"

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

type RepositoryDirectoryQuery struct {
	Format, Type, Query, Access, Sort string
	Limit, Offset                     int
	Descending, SkipStats             bool
}

type RepositoryDirectoryPage struct {
	Repositories []domain.Repository
	Stats        map[domain.RepoID]spi.OverviewStats
	Total        int
}

func (k *Kernel) ListRepositoriesWithStats(ctx context.Context, actor domain.Principal, format, kind string) ([]domain.Repository, map[domain.RepoID]spi.OverviewStats, error) {
	page, err := k.ListRepositoryDirectory(ctx, actor, RepositoryDirectoryQuery{Format: format, Type: kind})
	return page.Repositories, page.Stats, err
}

func (k *Kernel) ListRepositoryDirectory(ctx context.Context, actor domain.Principal, query RepositoryDirectoryQuery) (RepositoryDirectoryPage, error) {
	if query.Limit < 0 || query.Limit > 200 || query.Offset < 0 {
		return RepositoryDirectoryPage{}, domain.InvalidInput("invalid repository directory pagination")
	}
	if query.Limit == 0 && query.Offset > 0 {
		query.Limit = 50
	}
	var page RepositoryDirectoryPage
	err := k.withReadSnapshot(ctx, func(ctx context.Context) error {
		repos, readable, err := k.visibleRepositories(ctx, actor, query, false)
		if err != nil {
			return err
		}
		page.Total = len(repos)
		page.Repositories, err = k.repositoryDirectorySlice(ctx, query, repos, readable)
		if err != nil || query.SkipStats {
			return err
		}
		ids := make([]domain.RepoID, 0, len(page.Repositories))
		for _, repo := range page.Repositories {
			if readable[repo.ID] {
				ids = append(ids, repo.ID)
			}
		}
		page.Stats, err = k.batchRepositoryStats(ctx, ids)
		return err
	})
	return page, err
}

func (k *Kernel) repositoryDirectorySlice(ctx context.Context, query RepositoryDirectoryQuery, visible []domain.Repository, readable map[domain.RepoID]bool) ([]domain.Repository, error) {
	start := min(query.Offset, len(visible))
	size := len(visible) - start
	if query.Limit > 0 {
		size = min(query.Limit, size)
	}
	if size == 0 {
		return nil, nil
	}
	if query.Sort == "" || query.Sort == "name" {
		if query.Descending {
			slices.Reverse(visible)
		}
		return visible[start : start+size], nil
	}
	sorter, ok := k.store.(spi.RepositoryDirectorySorter)
	if !ok {
		return nil, domain.InvalidState("repository usage sorting is unavailable")
	}
	byID := make(map[domain.RepoID]domain.Repository, len(visible))
	readableIDs := make([]domain.RepoID, 0, len(readable))
	for _, repo := range visible {
		byID[repo.ID] = repo
		if readable[repo.ID] {
			readableIDs = append(readableIDs, repo.ID)
		}
	}
	order, err := sorter.SortRepositoryDirectory(ctx, repositoryIDs(visible), readableIDs, query.Sort, query.Descending, size, start)
	if err != nil {
		return nil, err
	}
	page := make([]domain.Repository, 0, len(order))
	for _, id := range order {
		if repo, ok := byID[id]; ok {
			page = append(page, repo)
		}
	}
	return page, nil
}

func (k *Kernel) repositoryDirectory(ctx context.Context, actor domain.Principal, format, kind string, withStats bool) ([]domain.Repository, map[domain.RepoID]spi.OverviewStats, error) {
	if withStats {
		return k.ListRepositoriesWithStats(ctx, actor, format, kind)
	}
	repos, _, err := k.visibleRepositories(ctx, actor, RepositoryDirectoryQuery{Format: format, Type: kind}, true)
	return repos, nil, err
}

func (k *Kernel) visibleRepositories(ctx context.Context, actor domain.Principal, query RepositoryDirectoryQuery, legacyWithoutStats bool) ([]domain.Repository, map[domain.RepoID]bool, error) {
	all, err := k.store.ListRepositories(ctx, query.Format, query.Type)
	if err != nil {
		return nil, nil, err
	}
	term := strings.ToLower(strings.TrimSpace(query.Query))
	all = slices.DeleteFunc(slices.Clone(all), func(repo domain.Repository) bool {
		if query.Access == "public" && !repo.AnonymousRead || query.Access == "private" && repo.AnonymousRead {
			return true
		}
		return term != "" && !strings.Contains(strings.ToLower(repo.Name), term) &&
			!strings.Contains(strings.ToLower(repo.Format), term) && !strings.Contains(string(repo.Type), term) &&
			!strings.Contains(strings.ToLower(repo.Description), term)
	})
	ctx, err = k.directoryContext(ctx, actor, all)
	if err != nil {
		return nil, nil, err
	}
	caps, err := k.Capabilities(ctx, actor)
	if err != nil {
		return nil, nil, err
	}
	platformAdmin := slices.Contains(caps, domain.CapRepoAdmin)
	readUsage := !legacyWithoutStats && (!query.SkipStats || query.Sort != "" && query.Sort != "name")
	admin := actor.Authenticated && actor.Role == domain.RoleAdmin
	visible := make([]domain.Repository, 0, len(all))
	full := make(map[domain.RepoID]bool)
	for _, repo := range all {
		repo.AllowedActions, err = k.repoActions(ctx, actor, repo, platformAdmin)
		if err != nil {
			return nil, nil, err
		}
		if admin && legacyWithoutStats {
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
			if readUsage {
				full[repo.ID] = check(auth.ResourceScope{})
			}
		}
	}
	return visible, full, nil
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
