package core

import (
	"context"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

// AssetScope derives authorization coordinates using the registered format driver.
func (k *Kernel) AssetScope(repo domain.Repository, path string, coordinate *spi.Coordinate) auth.ResourceScope {
	scope := auth.ResourceScope{Path: path}
	if coordinate == nil && k.formats != nil {
		if driver, ok := k.formats.Get(repo.Format); ok {
			_, parsed, err := driver.ParsePath(path)
			if err == nil {
				coordinate = parsed
			}
		}
	}
	if coordinate != nil {
		scope.Namespace, scope.Name = coordinate.Namespace, coordinate.Name
	}
	return scope
}

// A catalog namespace can include a kind or platform that is not part
// of the original grant. Always authorize those assets in their protocol scope.
func (k *Kernel) storedAssetScope(repo domain.Repository, path string, stored *spi.Coordinate) auth.ResourceScope {
	if stored != nil && k.formats != nil {
		if driver, ok := k.formats.Get(repo.Format); ok {
			if _, c, err := driver.ParsePath(path); err == nil && c != nil && c.CatalogNamespace != "" {
				return k.AssetScope(repo, path, c)
			}
		}
	}
	return k.AssetScope(repo, path, stored)
}

func (k *Kernel) authorizeAssetMutation(ctx context.Context, repo domain.Repository, path string, coordinate *spi.Coordinate) error {
	actor := auth.PrincipalFrom(ctx)
	if source, bound := spi.AssetMutationSource(ctx, repo.ID); bound {
		publication, active := ctx.Value(afterCommitKey{}).(*publicationEvents)
		if !actor.Authenticated || !active || publication.repo != repo.ID || source == "" || !auth.ValidResourcePath(source) {
			return domain.Forbidden("invalid asset mutation source")
		}
		return k.auth.AuthorizeRepositoryScope(ctx, actor, repo, domain.PermWrite, k.AssetScope(repo, source, nil))
	}
	if !actor.Authenticated && !auth.HasResourceScope(ctx) {
		return nil
	}
	return k.auth.AuthorizeRepositoryScope(ctx, actor, repo, domain.PermWrite, k.AssetScope(repo, path, coordinate))
}

func (k *Kernel) authorizeProtocolRead(ctx context.Context, repo domain.Repository, path string, coordinate *spi.Coordinate) error {
	if !auth.HasResourceScope(ctx) {
		return nil
	}
	return k.auth.AuthorizeRepositoryScope(ctx, auth.PrincipalFrom(ctx), repo, domain.PermRead, k.AssetScope(repo, path, coordinate))
}

// WithRepositoryAssetLock serializes protocol metadata read-modify-write operations.
func (k *Kernel) WithRepositoryAssetLock(ctx context.Context, repoID domain.RepoID, key string, mutate func(context.Context) error) error {
	if _, ok := k.store.(domain.Publisher); ok {
		return k.WithPublication(ctx, repoID, mutate)
	}
	leases, ok := k.store.(spi.LeaseStore)
	if !ok {
		return domain.InvalidState("repository asset locks are unavailable")
	}
	locked, err := leases.TryWithAdvisoryLock(ctx, "repository-asset:"+repoID.String()+":"+key, mutate)
	if err == nil && !locked {
		return domain.Conflict("another request is updating this package")
	}
	return err
}

// ProtocolAssetContext binds a multi-asset request to one of its logical resources.
func (k *Kernel) ProtocolAssetContext(ctx context.Context, repo domain.Repository, path string) context.Context {
	return auth.WithResourceScope(ctx, k.AssetScope(repo, path, nil))
}

// ProtocolDiscoveryContext allows entry into a request that checks each asset separately.
func (k *Kernel) ProtocolDiscoveryContext(ctx context.Context) context.Context {
	return auth.WithResourceScope(ctx, auth.ResourceScope{RepoDiscoveryOnly: true})
}
