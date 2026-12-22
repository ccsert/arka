package core

import (
	"context"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const directoryDeleteSamples = 20

type DirectoryDeletePreview struct {
	Prefix         string
	MatchedCount   int64
	CompanionCount int64
	TotalBytes     int64
	SamplePaths    []string
	DeniedCount    int64
	Allowed        bool
}

type DirectoryDeleteResult struct {
	Prefix       string
	DeletedCount int64
	DeletedBytes int64
}

type catalogDeleteDetail struct {
	RepoID       domain.RepoID `json:"repoId"`
	Prefix       string        `json:"prefix,omitempty"`
	DeletedCount int64         `json:"deletedCount"`
	DeletedBytes int64         `json:"deletedBytes"`
}

func directoryPrefix(raw string) (string, error) {
	if !auth.ValidResourcePath(raw) {
		return "", domain.InvalidInput("invalid directory prefix")
	}
	prefix := strings.Trim(raw, "/")
	if strings.TrimSpace(prefix) == "" || strings.Contains(prefix, "//") {
		return "", domain.InvalidInput("a non-root repository directory prefix is required")
	}
	return prefix, nil
}

func (k *Kernel) PreviewDirectoryDelete(ctx context.Context, actor domain.Principal, repoID domain.RepoID, raw string) (DirectoryDeletePreview, error) {
	prefix, err := directoryPrefix(raw)
	if err != nil {
		return DirectoryDeletePreview{}, err
	}
	mutations, ok := k.store.(spi.AssetMutationStore)
	if !ok {
		return DirectoryDeletePreview{}, domain.InvalidState("asset mutation service unavailable")
	}
	var preview DirectoryDeletePreview
	err = k.withReadSnapshot(ctx, func(ctx context.Context) error {
		repo, check, err := k.hostedDeleteAccess(ctx, actor, repoID)
		if err != nil {
			return err
		}
		preview, err = k.previewAssetDeletion(ctx, mutations, repo, spi.AssetSelection{Directory: prefix}, check)
		return err
	})
	return preview, err
}

func (k *Kernel) DeleteDirectory(ctx context.Context, actor domain.Principal, repoID domain.RepoID, raw, confirm string) (DirectoryDeleteResult, error) {
	prefix, err := directoryPrefix(raw)
	if err != nil {
		return DirectoryDeleteResult{}, err
	}
	if raw != confirm {
		return DirectoryDeleteResult{}, domain.InvalidInput("confirmPrefix must exactly match prefix")
	}
	return k.deleteSelectedAssets(ctx, actor, repoID, spi.AssetSelection{Directory: prefix}, "repository.directory.delete", repoID.String())
}

func (k *Kernel) hostedDeleteAccess(ctx context.Context, actor domain.Principal, repoID domain.RepoID) (domain.Repository, func(auth.ResourceScope) bool, error) {
	repo, err := k.store.GetRepository(ctx, repoID)
	if err != nil {
		return repo, nil, err
	}
	check, err := k.auth.RepositoryAccess(ctx, actor, repo, domain.PermWrite)
	if err != nil {
		return repo, nil, err
	}
	if !check(auth.ResourceScope{DeferWriteToPutAsset: true}) {
		return repo, nil, domain.Forbidden("insufficient repository permission")
	}
	if repo.Type != domain.RepoTypeHosted {
		return repo, nil, domain.InvalidState("asset deletion requires a hosted repository")
	}
	driver, ok := k.formats.Get(repo.Format)
	if !ok || !driver.Descriptor().Capabilities.HostedDirectoryDelete {
		return repo, nil, domain.InvalidState("this format does not support catalog asset deletion")
	}
	return repo, check, nil
}

func (k *Kernel) previewAssetDeletion(ctx context.Context, mutations spi.AssetMutationStore, repo domain.Repository, selection spi.AssetSelection, check func(auth.ResourceScope) bool) (DirectoryDeletePreview, error) {
	preview := DirectoryDeletePreview{Prefix: selection.Directory, SamplePaths: make([]string, 0, directoryDeleteSamples)}
	writable := repo.CheckWrite() == nil
	driver, _ := k.formats.Get(repo.Format)
	presentation := spi.PresentationFor(driver)
	err := mutations.WalkSelectedAssets(ctx, repo.ID, selection, func(a spi.SelectedAsset) {
		preview.MatchedCount++
		preview.TotalBytes += a.SizeBytes
		if !writable || !check(k.storedAssetScope(repo, a.Path, a.Coordinate)) {
			preview.DeniedCount++
		} else if selection.Directory != "" {
			if presentation.Role(a.Path, "").IsCompanion() {
				preview.CompanionCount++
			}
			if len(preview.SamplePaths) < directoryDeleteSamples {
				preview.SamplePaths = append(preview.SamplePaths, a.Path)
			}
		}
	})
	preview.Allowed = writable && preview.DeniedCount == 0
	return preview, err
}

func (k *Kernel) deleteSelectedAssets(ctx context.Context, actor domain.Principal, repoID domain.RepoID, selection spi.AssetSelection, action, resourceID string) (DirectoryDeleteResult, error) {
	if !actor.Authenticated || actor.UserID.IsZero() {
		return DirectoryDeleteResult{}, domain.Unauthorized("authentication required")
	}
	mutations, ok := k.store.(spi.AssetMutationStore)
	if !ok {
		return DirectoryDeleteResult{}, domain.InvalidState("asset mutation service unavailable")
	}
	var result DirectoryDeleteResult
	err := withPublicationEvents(ctx, repoID, func(ctx context.Context) error {
		return mutations.WithAssetMutation(ctx, repoID, func(ctx context.Context) error {
			// Re-read the account and effective grants under the same locks as the deletion.
			current, err := k.auth.RefreshPrincipal(ctx, actor)
			if err != nil {
				return err
			}
			repo, check, err := k.hostedDeleteAccess(ctx, current, repoID)
			if err != nil {
				return err
			}
			if err := repo.CheckWrite(); err != nil {
				return err
			}
			preview, err := k.previewAssetDeletion(ctx, mutations, repo, selection, check)
			if err != nil {
				return err
			}
			if !preview.Allowed {
				return domain.Forbidden("deletion includes assets outside the caller's write scope")
			}
			if preview.MatchedCount == 0 && selection.Directory == "" {
				return domain.NotFound("content not found")
			}
			n, err := mutations.DeleteSelectedAssets(ctx, repoID, selection)
			if err != nil {
				return err
			}
			if n != preview.MatchedCount {
				return domain.Conflict("asset selection changed during deletion")
			}
			detail := catalogDeleteDetail{repoID, selection.Directory, n, preview.TotalBytes}
			resourceType := "repository"
			if !selection.AssetID.IsZero() {
				resourceType = "asset"
			}
			if !selection.ArtifactID.IsZero() {
				resourceType = "artifact"
			}
			ev := (spi.Event{Actor: current.Username, Action: action, ResourceType: resourceType, ResourceID: resourceID, Outcome: "success"}).WithRepository(repo)
			if err := k.persistAuditedEvent(ctx, ev, action, detail); err != nil {
				return err
			}
			result = DirectoryDeleteResult{Prefix: selection.Directory, DeletedCount: n, DeletedBytes: preview.TotalBytes}
			return nil
		})
	})
	if err != nil {
		return DirectoryDeleteResult{}, err
	}
	return result, nil
}
