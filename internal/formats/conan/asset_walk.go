package conan

import (
	"context"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func walkVisibleAssets(ctx context.Context, rt spi.Runtime, repo domain.Repository, prefix string, visit func(domain.Asset) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	walker, ok := rt.(spi.RepositoryAssetWalker)
	if !ok {
		return domain.InvalidState("runtime does not support repository asset pagination")
	}

	// The maintenance walker is unfiltered. Load the caller's grants once
	// and apply them to each concrete path before it reaches the aggregate.
	var allowed func(domain.Asset) bool
	if auth.HasResourceScope(ctx) {
		scoped, ok := rt.(interface {
			Auth() *auth.Service
			AssetScope(domain.Repository, string, *spi.Coordinate) auth.ResourceScope
		})
		if !ok || scoped.Auth() == nil {
			return domain.InvalidState("runtime does not support scoped repository asset pagination")
		}
		check, err := scoped.Auth().RepositoryAccess(ctx, auth.PrincipalFrom(ctx), repo, domain.PermRead)
		if err != nil {
			return err
		}
		if !check(auth.ResourceScope{RepoDiscoveryOnly: true}) {
			return domain.Forbidden("insufficient repository permission")
		}
		if !check(auth.ResourceScope{}) {
			allowed = func(a domain.Asset) bool { return check(scoped.AssetScope(repo, a.Path, nil)) }
		}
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

func collectAssetMembers(ctx context.Context, req spi.ProtocolRequest, rt spi.Runtime, collectLocal, collectProxy func(domain.Repository) error) error {
	members := []domain.Repository{req.Repository}
	if req.Repository.Type == domain.RepoTypeGroup {
		var err error
		members, err = rt.ResolveGroupMembers(ctx, req.Repository, req.Principal)
		if err != nil {
			return err
		}
	}
	for _, member := range members {
		var err error
		switch member.Type {
		case domain.RepoTypeHosted:
			err = collectLocal(member)
		case domain.RepoTypeProxy:
			err = collectProxy(member)
		}
		if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
			return err
		}
	}
	return ctx.Err()
}
