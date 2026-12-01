package maven

import (
	"context"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

// hostedMetadataAccess returns a predicate for a restricted read and nil for a full repository read.
func hostedMetadataAccess(ctx context.Context, rt spi.Runtime, repo domain.Repository) (func(domain.Asset) bool, error) {
	var allowed func(domain.Asset) bool
	if auth.HasResourceScope(ctx) {
		scoped, ok := rt.(interface {
			Auth() *auth.Service
			AssetScope(domain.Repository, string, *spi.Coordinate) auth.ResourceScope
		})
		if !ok || scoped.Auth() == nil {
			return nil, domain.InvalidState("runtime does not support scoped repository asset pagination")
		}
		check, err := scoped.Auth().RepositoryAccess(ctx, auth.PrincipalFrom(ctx), repo, domain.PermRead)
		if err != nil {
			return nil, err
		}
		if !check(auth.ResourceScope{RepoDiscoveryOnly: true}) {
			return nil, domain.Forbidden("insufficient repository permission")
		}
		if !check(auth.ResourceScope{}) {
			allowed = func(a domain.Asset) bool { return check(scoped.AssetScope(repo, a.Path, nil)) }
		}
	}

	return allowed, nil
}

func walkVisibleAssets(ctx context.Context, rt spi.Runtime, repo domain.Repository, prefix string, allowed func(domain.Asset) bool, visit func(domain.Asset) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	walker, ok := rt.(spi.RepositoryAssetWalker)
	if !ok {
		return domain.InvalidState("runtime does not support repository asset pagination")
	}

	var scanned bool
	err := walker.WalkRepositoryAssets(ctx, repo.ID, prefix, func(a domain.Asset) error {
		scanned = true
		if err := ctx.Err(); err != nil {
			return err
		}
		if !strings.HasPrefix(a.Path, prefix) || allowed != nil && !allowed(a) {
			return nil
		}
		return visit(a)
	})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if scanned && domain.IsCode(err, domain.ErrCodeNotFound) {
		return domain.StorageError("repository asset scan ended before all pages were read", err)
	}
	return err
}
