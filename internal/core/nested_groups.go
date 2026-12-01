package core

import (
	"context"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

// ResolveGroupMembers retains alternate paths for discovery. A concrete path
// is de-duplicated only after each ancestor and the leaf passed authorization.
func (k *Kernel) ResolveGroupMembers(ctx context.Context, group domain.Repository, p domain.Principal) ([]domain.Repository, error) {
	if group.Type != domain.RepoTypeGroup {
		return nil, domain.InvalidInput("repository is not a group")
	}
	if k.store == nil {
		return nil, domain.InvalidState("group repository store unavailable")
	}
	var leaves []domain.Repository
	err := k.withReadSnapshot(ctx, func(ctx context.Context) error {
		load := k.store.GetRepository
		if store, ok := k.store.(interface {
			ReadRepositoryGraph(context.Context, domain.RepoID) ([]domain.Repository, error)
		}); ok {
			repos, err := store.ReadRepositoryGraph(ctx, group.ID)
			if err != nil {
				return err
			}
			nodes := make(map[domain.RepoID]domain.Repository, len(repos))
			for _, repo := range repos {
				nodes[repo.ID] = repo
			}
			load = func(_ context.Context, id domain.RepoID) (domain.Repository, error) {
				if repo, ok := nodes[id]; ok {
					return repo, nil
				}
				return domain.Repository{}, domain.NotFound("repository not found")
			}
		}
		root, err := load(ctx, group.ID)
		if err != nil {
			return err
		}
		if err := k.auth.AuthorizeRepository(ctx, p, root, domain.PermRead); err != nil {
			return err
		}
		loadNode := func(id domain.RepoID) (domain.Repository, error) { return load(ctx, id) }
		visible := func(r domain.Repository) (bool, error) {
			if !r.Online {
				return false, nil
			}
			err := k.auth.AuthorizeRepository(ctx, p, r, domain.PermRead)
			if domain.IsCode(err, domain.ErrCodeForbidden) || domain.IsCode(err, domain.ErrCodeUnauthorized) {
				return false, nil
			}
			if err == nil && !auth.ResourceScopeFrom(ctx).RepoDiscoveryOnly {
				err = k.authorizeProxyPath(ctx, r, auth.ResourceScopeFrom(ctx).Path)
				if domain.IsCode(err, domain.ErrCodeForbidden) {
					return false, nil
				}
			}
			return err == nil, err
		}
		seen := make(map[domain.RepoID]bool)
		return domain.WalkGroup(root, loadNode, visible, func(r domain.Repository) {
			if !auth.ResourceScopeFrom(ctx).RepoDiscoveryOnly && seen[r.ID] {
				return
			}
			seen[r.ID] = true
			leaves = append(leaves, r)
		})
	})
	if err != nil {
		return nil, err
	}
	return leaves, nil
}

type groupDownloadGuard struct{ spi.DownloadGuard }

func (g groupDownloadGuard) CheckDownload(ctx context.Context, repo domain.Repository, asset domain.Asset) error {
	for _, ancestor := range repo.GroupAncestors {
		if err := g.DownloadGuard.CheckDownload(ctx, ancestor, asset); err != nil {
			return err
		}
	}
	return g.DownloadGuard.CheckDownload(ctx, repo, asset)
}
func (g groupDownloadGuard) CheckDownloadDelivery(ctx context.Context, repo domain.Repository, asset domain.Asset) (spi.DownloadDelivery, error) {
	p, ok := g.DownloadGuard.(spi.DownloadDeliveryGuard)
	if !ok {
		return spi.DownloadDelivery{}, g.CheckDownload(ctx, repo, asset)
	}
	delivery := spi.DownloadDelivery{AllowPresign: true}
	check := func(repo domain.Repository) error {
		v, err := p.CheckDownloadDelivery(ctx, repo, asset)
		delivery.AllowPresign = delivery.AllowPresign && v.AllowPresign
		delivery.NoStore = delivery.NoStore || v.NoStore
		return err
	}
	for _, ancestor := range repo.GroupAncestors {
		if err := check(ancestor); err != nil {
			return delivery, err
		}
	}
	err := check(repo)
	return delivery, err
}

func (g groupDownloadGuard) AllowUnbufferedDownload(ctx context.Context, repo domain.Repository) (bool, error) {
	p, ok := g.DownloadGuard.(spi.UnbufferedDownloadGuard)
	if !ok {
		return false, nil
	}
	for _, ancestor := range repo.GroupAncestors {
		if allow, err := p.AllowUnbufferedDownload(ctx, ancestor); !allow || err != nil {
			return false, err
		}
	}
	return p.AllowUnbufferedDownload(ctx, repo)
}
