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

type SearchAssetResult struct {
	spi.AssetSearchMatch
	Repository domain.Repository
}

func (k *Kernel) SearchAssets(ctx context.Context, actor domain.Principal, q SearchAssetsQuery) ([]SearchAssetResult, int64, error) {
	if q.Limit == 0 {
		q.Limit = 50
	}
	if q.Limit < 1 || q.Limit > 200 || q.Offset < 0 {
		return nil, 0, domain.InvalidInput("limit must be between 1 and 200 and offset must be non-negative")
	}
	repos, err := k.store.ListRepositories(ctx, q.Format, "")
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
	repoID, _ := domain.ParseRepoID(q.Repository)
	for _, repo := range repos {
		if !repo.Online || q.Repository != "" && q.Repository != repo.Name && repoID != repo.ID {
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
		}
	}
	items := make([]SearchAssetResult, 0, q.Limit)
	var total int64
	q.SHA256, q.SHA1, q.MD5 = strings.ToLower(q.SHA256), strings.ToLower(q.SHA1), strings.ToLower(q.MD5)
	err = k.store.SearchAssets(ctx, ids, q.AssetSearchFilters, func(match spi.AssetSearchMatch) {
		a, ok := access[match.Asset.RepoID]
		if !ok || !a.unscoped && !a.check(k.AssetScope(a.repo, match.Asset.Path, nil)) {
			return
		}
		if total >= int64(q.Offset) && len(items) < q.Limit {
			items = append(items, SearchAssetResult{match, a.repo})
		}
		total++
	})
	if err != nil {
		return nil, 0, err
	}
	return items, total, nil
}
