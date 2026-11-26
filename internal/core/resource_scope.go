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

func (k *Kernel) authorizeAssetMutation(ctx context.Context, repo domain.Repository, path string, coordinate *spi.Coordinate) error {
	actor := auth.PrincipalFrom(ctx)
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
