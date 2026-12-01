package core

import (
	"context"
	"encoding/json"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/security"
	"github.com/ccsert/arka/internal/spi"
)

func (k *Kernel) MetadataCatalogRevision(ctx context.Context, id domain.RepoID, principal domain.Principal) (spi.MetadataCatalogRevision, error) {
	store, ok := k.store.(interface {
		ReadMetadataCatalogRevision(context.Context, domain.RepoID) (string, time.Time, error)
	})
	grants, hasGrants := k.store.(spi.RBACGrantStore)
	if !ok || !hasGrants || !k.auth.UsesGrantStore(grants) {
		return spi.MetadataCatalogRevision{}, nil
	}
	if guard, ok := k.downloadGuard.(groupDownloadGuard); ok {
		// A custom guard can make decisions outside the revision authority.
		if _, ok := guard.DownloadGuard.(*security.Service); !ok {
			return spi.MetadataCatalogRevision{}, nil
		}
	}
	revision, expires, err := store.ReadMetadataCatalogRevision(ctx, id)
	if err == nil {
		err = k.auth.RecheckAPIToken(ctx, principal)
	}
	return spi.MetadataCatalogRevision{Value: revision, Expires: expires}, err
}

func (k *Kernel) MetadataCatalogRepository(ctx context.Context, addressed domain.Repository, principal domain.Principal) (domain.Repository, error) {
	repo, err := k.store.GetRepository(ctx, addressed.ID)
	if err != nil {
		return repo, err
	}
	if repo.Type != addressed.Type || repo.Format != addressed.Format {
		return repo, domain.Conflict("metadata repository changed during read")
	}
	if principal.Authenticated {
		user, err := k.store.GetUser(ctx, principal.UserID)
		if err != nil {
			return repo, err
		}
		role := user.Role
		if role != domain.RoleAdmin {
			if teams, ok := k.store.(spi.TeamStore); ok {
				list, err := teams.ListUserTeams(ctx, user.ID)
				if err != nil {
					return repo, err
				}
				for _, team := range list {
					if team.Role == domain.RoleAdmin {
						role = domain.RoleAdmin
						break
					}
				}
			}
		}
		if user.Disabled || principal.Role != role {
			return repo, domain.Unauthorized("account authorization changed")
		}
	}
	return repo, k.Authorize(ctx, principal, repo, domain.PermRead)
}

func (*Kernel) MetadataCatalogScope(ctx context.Context) string {
	query, _ := ctx.Value(routingQueryKey{}).(string)
	resource, _ := ctx.Value(proxyResourcePathKey{}).(proxyResourcePath)
	evidence, _ := ctx.Value(releaseEvidenceKey{}).(bool)
	scope, _ := json.Marshal(struct {
		Scope                           auth.ResourceScope
		Query, CachePath, CanonicalPath string
		Evidence, HasResourceScope      bool
	}{auth.ResourceScopeFrom(ctx), query, resource.cache, resource.canonical, evidence, auth.HasResourceScope(ctx)})
	return string(scope)
}

func (k *Kernel) CacheMetadataMembers(ctx context.Context, key string, until time.Time, build func() ([]spi.MetadataMember, int, error)) ([]spi.MetadataMember, error) {
	return k.metadataMembers.GetUntil(ctx, key, until, build)
}

func (k *Kernel) CacheMetadataLookup(ctx context.Context, key string, build func() (domain.Asset, int, time.Time, error)) (domain.Asset, error) {
	return k.metadataLookups.GetExpiring(ctx, key, build)
}

func (*Kernel) MetadataProxyExpiry(repo domain.Repository, asset domain.Asset, opts spi.ProxyCacheOptions) time.Time {
	if asset.CachedAt == nil {
		return time.Time{}
	}
	return asset.CachedAt.Add(effectiveProxyTTL(repo.Upstream, opts.Mutable))
}

func (k *Kernel) MetadataProxyMissExpiry(ctx context.Context, repo domain.Repository, path string) time.Time {
	if repo.Upstream == nil || repo.Upstream.NegativeCacheTTLSec <= 0 || ctx.Value(releaseEvidenceKey{}) == true {
		return time.Time{}
	}
	return k.proxyCache.negativeCacheExpiry(proxyCacheKeyFor(ctx, repo, path))
}

func (k *Kernel) CacheMetadataInventory(ctx context.Context, key string, until time.Time, build func() (spi.MetadataInventory, int, error)) (spi.MetadataInventory, error) {
	return k.metadataInventories.GetUntil(ctx, key, until, build)
}

func (k *Kernel) MetadataPathRead(ctx context.Context, p domain.Principal, repo domain.Repository) (func(string) (bool, error), error) {
	access, err := k.auth.RepositoryAccess(ctx, p, repo, domain.PermRead)
	if domain.IsCode(err, domain.ErrCodeForbidden) {
		return func(string) (bool, error) { return false, nil }, nil
	}
	if err != nil {
		return nil, err
	}
	var route func(context.Context, string) error
	if repo.Type == domain.RepoTypeProxy {
		route, err = k.proxyPathCheck(ctx, repo.ID)
		if err != nil {
			return nil, err
		}
	}
	return func(path string) (bool, error) {
		if !access(k.AssetScope(repo, path, nil)) {
			return false, nil
		}
		if route != nil && path != "" {
			err := route(ctx, k.canonicalProxyPath(ctx, repo, path))
			if domain.IsCode(err, domain.ErrCodeForbidden) {
				return false, nil
			}
			return err == nil, err
		}
		return true, nil
	}, nil
}

func (k *Kernel) EvaluateMetadataDownloads(ctx context.Context, repo domain.Repository, assets []domain.Asset, consume func(int, error) error) error {
	check := func(ctx context.Context) error {
		for i, asset := range assets {
			if err := consume(i, k.CheckDownload(ctx, repo, asset)); err != nil {
				return err
			}
		}
		return nil
	}
	store, ok := k.store.(interface {
		WithMetadataDownloadEvidence(context.Context, domain.Repository, []domain.Asset, func(context.Context) error) error
	})
	if !ok || k.downloadGuard == nil {
		return check(ctx)
	}
	started := false
	err := store.WithMetadataDownloadEvidence(ctx, repo, assets, func(ctx context.Context) error {
		started = true
		return check(ctx)
	})
	if err != nil && !started {
		// Preserve the usual audit-mode and exemption semantics if speculative
		// prefetching failed on evidence an individual decision need not read.
		return check(ctx)
	}
	return err
}

// MetadataProxyAssets looks up cached files after applying HeadAsset's own
// resource authorization. A present zero asset marks a forbidden path.
func (k *Kernel) MetadataProxyAssets(ctx context.Context, repo domain.Repository, paths []string) (map[string]domain.Asset, error) {
	store, ok := k.store.(interface {
		ReadMetadataAssets(context.Context, domain.RepoID, []string) (map[string]domain.Asset, error)
	})
	if !ok {
		result := make(map[string]domain.Asset)
		for _, path := range paths {
			a, err := k.HeadAsset(ctx, repo, path)
			if domain.IsCode(err, domain.ErrCodeNotFound) {
				continue
			}
			if err != nil && !domain.IsCode(err, domain.ErrCodeForbidden) {
				return nil, err
			}
			result[path] = a
		}
		return result, nil
	}
	checkRoute, err := k.proxyPathCheck(ctx, repo.ID)
	if err != nil {
		return nil, err
	}
	checkAccess := func(auth.ResourceScope) bool { return true }
	if auth.HasResourceScope(ctx) {
		checkAccess, err = k.auth.RepositoryAccess(ctx, auth.PrincipalFrom(ctx), repo, domain.PermRead)
		if err != nil {
			return nil, err
		}
	}
	var permitted, forbidden []string
	for _, path := range paths {
		if checkRoute != nil {
			if err := checkRoute(ctx, k.canonicalProxyPath(ctx, repo, path)); err != nil {
				if !domain.IsCode(err, domain.ErrCodeForbidden) {
					return nil, err
				}
				forbidden = append(forbidden, path)
				continue
			}
		}
		if checkAccess(k.AssetScope(repo, path, nil)) {
			permitted = append(permitted, path)
		} else {
			forbidden = append(forbidden, path)
		}
	}
	result, err := store.ReadMetadataAssets(ctx, repo.ID, permitted)
	if err != nil {
		return nil, err
	}
	for _, path := range forbidden {
		result[path] = domain.Asset{}
	}
	return result, nil
}
