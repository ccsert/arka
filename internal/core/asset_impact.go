package core

import (
	"context"
	"io"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (k *Kernel) AssetDeleteImpact(ctx context.Context, p domain.Principal, id domain.RepoID, path, subject, name string) (domain.AssetImpact, error) {
	var result domain.AssetImpact
	var inspect func(context.Context)
	err := k.withReadSnapshot(ctx, func(ctx context.Context) error {
		repo, err := k.store.GetRepository(ctx, id)
		if err != nil {
			return err
		}
		driver, _ := k.formats.Get(repo.Format)
		resolver, named := driver.(spi.NamedReferenceResolver)
		if name != "" || subject != "" {
			if !named || path != "" || subject == "" || name == "" {
				return domain.InvalidInput("provide a path or a valid named reference")
			}
			var ok bool
			path, ok = resolver.NamedReferencePath(subject, name)
			if !ok {
				return domain.InvalidInput("invalid named reference")
			}
		}
		if path == "" || strings.HasPrefix(path, "/") || !auth.ValidResourcePath(path) {
			return domain.InvalidInput("invalid asset path")
		}
		if err := k.auth.AuthorizeRepositoryScope(ctx, p, repo, domain.PermWrite, k.AssetScope(repo, path, nil)); err != nil {
			return err
		}
		if err := repo.CheckWrite(); err != nil {
			return err
		}
		a, err := k.store.GetAssetByPath(ctx, id, path)
		if err != nil {
			return err
		}
		// Build names and other paths can reveal repositories outside a
		// writer's scope. Only platform admins get the extended inventory.
		if auth.RequireAdmin(p) == nil {
			store, ok := k.store.(spi.AssetImpactStore)
			if !ok {
				return domain.InvalidState("asset impact unavailable")
			}
			var prefix string
			if provider, ok := driver.(spi.SearchPrimaryAssets); named && ok {
				prefix = provider.PrimaryAssetPathPrefix()
			}
			result, err = store.AssetImpact(ctx, a, prefix)
			if err != nil {
				return err
			}
			result.Detailed = true
			// Avoid holding a PostgreSQL snapshot during object storage I/O.
			if graph, ok := driver.(spi.ReferenceGraphInspector); ok && repo.Type == domain.RepoTypeHosted && graph.IsReferenceRoot(a.Path) {
				inspect = func(ctx context.Context) { k.inspectReferenceImpact(ctx, repo, a, graph, &result) }
			}
		}
		if graph, ok := driver.(spi.ReferenceGraphInspector); !ok || graph.IsReferenceRoot(a.Path) {
			result.RecoveryDays, err = k.manualRecoveryDays(ctx, repo)
		}
		if err != nil {
			return err
		}
		result.Path, result.SHA256, result.SizeBytes = a.Path, a.SHA256, a.SizeBytes
		return nil
	})
	if err == nil && inspect != nil {
		inspect(ctx)
	}
	return result, err
}

// DeleteReviewedAsset verifies the bytes and current permission under the
// same repository and RBAC locks used for a directory deletion.
func (k *Kernel) DeleteReviewedAsset(ctx context.Context, p domain.Principal, id domain.RepoID, path, expected string, recoveryDays int) error {
	store, ok := k.store.(spi.AssetMutationStore)
	if !ok {
		return domain.InvalidState("asset mutation unavailable")
	}
	return withPublicationEvents(ctx, id, func(ctx context.Context) error {
		return store.WithAssetMutation(ctx, id, func(ctx context.Context) error {
			current, err := k.auth.RefreshPrincipal(ctx, p)
			if err != nil {
				return err
			}
			repo, err := k.store.GetRepository(ctx, id)
			if err != nil {
				return err
			}
			if err := k.auth.AuthorizeRepositoryScope(ctx, current, repo, domain.PermWrite, k.AssetScope(repo, path, nil)); err != nil {
				return err
			}
			a, err := k.store.GetAssetByPath(ctx, id, path)
			if domain.IsCode(err, domain.ErrCodeNotFound) || err == nil && a.SHA256 != expected {
				return domain.Conflict("file changed or disappeared after preview")
			}
			if err != nil {
				return err
			}
			if recoveryDays != 0 {
				driver, _ := k.formats.Get(repo.Format)
				if graph, ok := driver.(spi.ReferenceGraphInspector); ok && !graph.IsReferenceRoot(path) {
					return domain.InvalidInput("only mutable names support reviewed recovery")
				}
			}
			if err := k.holdManualDeletion(ctx, repo, current.UserID, path, recoveryDays, []domain.AssetID{a.ID}); err != nil {
				return err
			}
			return k.DeleteAsset(ctx, repo, path)
		})
	})
}

func (k *Kernel) inspectReferenceImpact(ctx context.Context, repo domain.Repository, a domain.Asset, graph spi.ReferenceGraphInspector, result *domain.AssetImpact) {
	result.Direct = &domain.DirectReferences{}
	result.Dependencies = &domain.ReferenceGraph{}
	const maxPreview = 1 << 20
	if a.SizeBytes > maxPreview {
		return
	}
	current, body, err := k.GetAsset(ctx, repo, a.Path)
	if err != nil {
		return
	}
	defer body.Close()
	if current.ID != a.ID || current.SHA256 != a.SHA256 {
		return
	}
	data, err := io.ReadAll(io.LimitReader(body, maxPreview+1))
	if err != nil || int64(len(data)) != a.SizeBytes {
		return
	}
	direct := graph.InspectNamedReference(data)
	result.Direct = &direct
	if !direct.Complete {
		return
	}
	if dependencies, err := k.inspectDependencies(ctx, repo, graph, []domain.Asset{a}, true, data); err == nil {
		result.Dependencies = dependencies
	}
}
