package core

import (
	"context"
	"regexp"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type NamedReferenceVersion struct {
	Name, Digest string
}

var exactReferenceDigest = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

func (k *Kernel) DeleteNamedReferences(ctx context.Context, repo domain.Repository, subject string, items []NamedReferenceVersion, recoveryDays int) error {
	if repo.Type != domain.RepoTypeHosted || len(items) == 0 || len(items) > 20 {
		return domain.InvalidInput("named reference deletion requires a hosted repository and between 1 and 20 references")
	}
	driver, _ := k.Formats().Get(repo.Format)
	resolver, ok := driver.(spi.NamedReferenceResolver)
	if !ok {
		return domain.InvalidInput("named reference deletion is unavailable for this format")
	}

	paths := make([]string, 0, len(items))
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		path, ok := resolver.NamedReferencePath(subject, item.Name)
		if !ok || seen[path] || !exactReferenceDigest.MatchString(item.Digest) {
			return domain.InvalidInput("each entry must identify a unique mutable name and exact digest")
		}
		seen[path] = true
		scope := k.AssetScope(repo, path, nil)
		for _, perm := range []domain.Permission{domain.PermRead, domain.PermWrite} {
			if err := k.Auth().AuthorizeRepositoryScope(ctx, auth.PrincipalFrom(ctx), repo, perm, scope); err != nil {
				return err
			}
		}
		paths = append(paths, path)
	}
	mutations, ok := k.store.(spi.AssetMutationStore)
	if !ok {
		return domain.InvalidState("asset mutation service unavailable")
	}
	return withPublicationEvents(ctx, repo.ID, func(ctx context.Context) error {
		return mutations.WithAssetMutation(ctx, repo.ID, func(ctx context.Context) error {
			actor, err := k.auth.RefreshPrincipal(ctx, auth.PrincipalFrom(ctx))
			if err != nil {
				return err
			}
			ctx = auth.WithPrincipal(ctx, actor)
			current, err := k.store.GetRepository(ctx, repo.ID)
			if err != nil {
				return err
			}
			if current.Format != repo.Format || current.Type != domain.RepoTypeHosted || !current.Online {
				return domain.Conflict("repository changed; preview again")
			}
			if err := current.CheckWrite(); err != nil {
				return err
			}
			ids := make([]domain.AssetID, 0, len(paths))
			for i, path := range paths {
				for _, perm := range []domain.Permission{domain.PermRead, domain.PermWrite} {
					if err := k.Auth().AuthorizeRepositoryScope(ctx, actor, current, perm, k.AssetScope(current, path, nil)); err != nil {
						return err
					}
				}
				a, err := k.HeadAsset(ctx, current, path)
				if domain.IsCode(err, domain.ErrCodeNotFound) || (err == nil && a.SHA256 != strings.TrimPrefix(items[i].Digest, "sha256:")) {
					return domain.Conflict("a named reference moved or disappeared after preview; no references were deleted")
				}
				if err != nil {
					return err
				}
				ids = append(ids, a.ID)
			}
			if recoveryDays != 0 {
				holder, ok := k.store.(spi.ManualRecoveryStore)
				if !ok || !k.SupportsRetentionRecovery(current) {
					return domain.InvalidState("reference recovery unavailable")
				}
				if err := holder.HoldManualDeletion(ctx, spi.ManualDeletion{RepoID: repo.ID, ActorID: actor.UserID, Target: subject, NamedReferences: true, Days: recoveryDays, IDs: ids}); err != nil {
					return err
				}
			}
			for _, path := range paths {
				if err := k.DeleteAsset(ctx, current, path); err != nil {
					return err
				}
			}
			return nil
		})
	})
}
