package core

import (
	"context"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (k *Kernel) propertyAsset(ctx context.Context, store spi.AssetPropertyStore, actor domain.Principal, repo domain.Repository, assetID domain.AssetID, perm domain.Permission) error {
	check, err := k.auth.RepositoryAccess(ctx, actor, repo, perm)
	if err != nil {
		return err
	}
	if !check(auth.ResourceScope{RepoDiscoveryOnly: true, DeferWriteToPutAsset: true}) {
		return domain.Forbidden("insufficient repository permission")
	}
	asset, err := store.GetAssetByID(ctx, assetID)
	if err != nil {
		return err
	}
	if asset.RepoID != repo.ID {
		if perm != domain.PermRead || repo.Type != domain.RepoTypeGroup {
			return domain.NotFound("asset not found")
		}
		if !check(k.AssetScope(repo, asset.Path, nil)) {
			return domain.Forbidden("insufficient repository permission")
		}
		members, err := k.ResolveGroupMembers(k.ProtocolAssetContext(ctx, repo, asset.Path), repo, actor)
		if err != nil {
			return err
		}
		for _, member := range members {
			if member.ID != asset.RepoID {
				continue
			}
			memberCheck, err := k.auth.RepositoryAccess(ctx, actor, member, domain.PermRead)
			if err != nil {
				if domain.IsCode(err, domain.ErrCodeForbidden) || domain.IsCode(err, domain.ErrCodeUnauthorized) {
					continue
				}
				return err
			}
			if memberCheck(k.AssetScope(member, asset.Path, nil)) {
				return nil
			}
		}
		return domain.NotFound("asset not found")
	}
	if !check(k.AssetScope(repo, asset.Path, nil)) {
		return domain.Forbidden("insufficient repository permission")
	}
	return nil
}

func (k *Kernel) GetAssetProperties(ctx context.Context, actor domain.Principal, repo domain.RepoID, asset domain.AssetID) ([]domain.PropertyEntry, error) {
	store, ok := k.store.(spi.AssetPropertyStore)
	if !ok {
		return nil, domain.InvalidState("asset properties are unavailable")
	}
	var entries []domain.PropertyEntry
	err := k.withReadSnapshot(ctx, func(ctx context.Context) error {
		repository, err := k.store.GetRepository(ctx, repo)
		if err != nil {
			return err
		}
		if err := k.propertyAsset(ctx, store, actor, repository, asset, domain.PermRead); err != nil {
			return err
		}
		entries, err = store.ListAssetProperties(ctx, asset)
		return err
	})
	return entries, err
}

func (k *Kernel) SetAssetProperties(ctx context.Context, actor domain.Principal, repo domain.RepoID, asset domain.AssetID, entries []domain.PropertyEntry, mode string) ([]domain.PropertyEntry, error) {
	if mode == "" {
		mode = "merge"
	}
	if mode != "merge" && mode != "replace" {
		return nil, domain.InvalidInput("property mode must be merge or replace")
	}
	if err := domain.ValidateProperties(entries); err != nil {
		return nil, err
	}
	var saved []domain.PropertyEntry
	err := k.mutateProperties(ctx, actor, repo, asset, mode, func(ctx context.Context, store spi.AssetPropertyStore) error {
		var err error
		saved, err = store.SaveAssetProperties(ctx, asset, entries, mode == "replace")
		return err
	})
	return saved, err
}

func (k *Kernel) RemoveAssetProperty(ctx context.Context, actor domain.Principal, repo domain.RepoID, asset domain.AssetID, key string) error {
	if err := domain.ValidatePropertyKey(key); err != nil {
		return err
	}
	return k.mutateProperties(ctx, actor, repo, asset, "delete", func(ctx context.Context, store spi.AssetPropertyStore) error {
		return store.DeleteAssetProperty(ctx, asset, key)
	})
}

func (k *Kernel) mutateProperties(ctx context.Context, actor domain.Principal, repo domain.RepoID, asset domain.AssetID, mode string, apply func(context.Context, spi.AssetPropertyStore) error) error {
	store, ok := k.store.(spi.BuildStore)
	if !ok {
		return domain.InvalidState("asset properties are unavailable")
	}
	return withPublicationEvents(ctx, repo, func(ctx context.Context) error {
		return store.WithBuildWrite(ctx, []domain.RepoID{repo}, repo, func(ctx context.Context) error {
			repository, err := k.store.GetRepository(ctx, repo)
			if err != nil {
				return err
			}
			if err := k.propertyAsset(ctx, store, actor, repository, asset, domain.PermWrite); err != nil {
				return err
			}
			if err := apply(ctx, store); err != nil {
				return err
			}
			detail := struct {
				RepositoryID domain.RepoID `json:"repositoryId"`
				Mode         string        `json:"mode"`
			}{repo, mode}
			action := "asset.properties.updated"
			if mode == "delete" {
				action = "asset.properties.deleted"
			}
			ev := (spi.Event{Action: action, Actor: actor.Username, ResourceType: "asset", ResourceID: asset.String(), Outcome: "success"}).WithRepository(repository)
			return k.persistAuditedEvent(ctx, ev, "asset.properties.updated", detail)
		})
	})
}
