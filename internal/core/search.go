package core

import (
	"context"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type SearchAssetsQuery struct {
	spi.AssetSearchFilters
	Format, Repository string
	Limit, Offset      int
}

type SearchAssetResult = spi.AssetSearchMatch

func (k *Kernel) SearchAssets(ctx context.Context, actor domain.Principal, q SearchAssetsQuery) ([]SearchAssetResult, int64, error) {
	if q.Limit == 0 {
		q.Limit = 50
	}
	if q.Limit < 1 || q.Limit > 200 || q.Offset < 0 {
		return nil, 0, domain.InvalidInput("limit must be between 1 and 200 and offset must be non-negative")
	}
	q.SHA256, q.SHA1, q.MD5 = strings.ToLower(q.SHA256), strings.ToLower(q.SHA1), strings.ToLower(q.MD5)
	if catalog, ok := k.store.(spi.CatalogSearchStore); ok {
		grants, _ := k.store.(spi.RBACGrantStore)
		if auth.RequireAdmin(actor) == nil || !actor.Authenticated || k.auth.UsesGrantStore(grants) {
			page, err := catalog.SearchCatalogPage(ctx, actor, q.Format, q.Repository, q.AssetSearchFilters, q.Limit, q.Offset)
			if err != nil {
				return nil, 0, err
			}
			if !page.RequiresPathAuth {
				return page.Items, page.Total, nil
			}
		}
	}
	var result []SearchAssetResult
	var total int64
	err := k.withReadSnapshot(ctx, func(ctx context.Context) error {
		var err error
		result, total, err = k.searchAssets(ctx, actor, q)
		return err
	})
	return result, total, err
}

func (k *Kernel) searchAssets(ctx context.Context, actor domain.Principal, q SearchAssetsQuery) ([]SearchAssetResult, int64, error) {
	repos, err := k.searchRepositories(ctx, q)
	if err != nil {
		return nil, 0, err
	}
	ctx, err = k.directoryContext(ctx, actor, repos)
	if err != nil {
		return nil, 0, err
	}
	type repositoryAccess struct {
		repo     domain.Repository
		check    func(auth.ResourceScope) bool
		unscoped bool
	}
	access := make(map[domain.RepoID]repositoryAccess, len(repos))
	ids := make([]domain.RepoID, 0, len(repos))
	allFull := true
	for _, repo := range repos {
		if !repo.Online || q.Format != "" && q.Format != repo.Format {
			continue
		}
		check, err := k.auth.RepositoryAccess(ctx, actor, repo, domain.PermRead)
		if domain.IsCode(err, domain.ErrCodeUnauthorized) || domain.IsCode(err, domain.ErrCodeForbidden) {
			continue
		}
		if err != nil {
			return nil, 0, err
		}
		if check(auth.ResourceScope{RepoDiscoveryOnly: true}) {
			access[repo.ID] = repositoryAccess{repo, check, check(auth.ResourceScope{})}
			ids = append(ids, repo.ID)
			allFull = allFull && access[repo.ID].unscoped
		}
	}
	items := make([]SearchAssetResult, 0, q.Limit)
	var total int64
	allowed := func(id domain.RepoID, path string) bool {
		a, ok := access[id]
		return ok && (a.unscoped || a.check(k.AssetScope(a.repo, path, nil)))
	}
	withRepository := func(match spi.AssetSearchMatch) spi.AssetSearchMatch {
		repo := access[match.Asset.RepoID].repo
		match.Repository = spi.AssetSearchRepository{ID: repo.ID, Name: repo.Name, Format: repo.Format, Type: repo.Type}
		return match
	}
	if pager, ok := k.store.(interface {
		SearchAssetsPage(context.Context, []domain.RepoID, spi.AssetSearchFilters, int, int, func(domain.RepoID, string) bool) ([]spi.AssetSearchMatch, int64, error)
	}); ok {
		if allFull {
			allowed = nil
		}
		matches, total, err := pager.SearchAssetsPage(ctx, ids, q.AssetSearchFilters, q.Limit, q.Offset, allowed)
		if err != nil {
			return nil, 0, err
		}
		for i := range matches {
			matches[i] = withRepository(matches[i])
		}
		return matches, total, nil
	}
	err = k.store.SearchAssets(ctx, ids, q.AssetSearchFilters, func(match spi.AssetSearchMatch) {
		if !allowed(match.Asset.RepoID, match.Asset.Path) {
			return
		}
		if total >= int64(q.Offset) && len(items) < q.Limit {
			items = append(items, withRepository(match))
		}
		total++
	})
	if err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func (k *Kernel) searchRepositories(ctx context.Context, q SearchAssetsQuery) ([]domain.Repository, error) {
	if q.Repository == "" {
		return k.store.ListRepositories(ctx, q.Format, "")
	}
	var repos []domain.Repository
	repo, err := k.store.GetRepositoryByName(ctx, q.Repository)
	if err == nil {
		repos = append(repos, repo)
	} else if !domain.IsCode(err, domain.ErrCodeNotFound) {
		return nil, err
	}
	// A legal repository name can itself be another repository's UUID.
	if id, err := domain.ParseRepoID(q.Repository); err == nil && id != repo.ID {
		other, err := k.store.GetRepository(ctx, id)
		if err == nil {
			repos = append(repos, other)
		} else if !domain.IsCode(err, domain.ErrCodeNotFound) {
			return nil, err
		}
	}
	return repos, nil
}
