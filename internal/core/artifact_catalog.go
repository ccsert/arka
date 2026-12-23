package core

import (
	"context"
	"path"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type CatalogItem struct {
	Assets []spi.CatalogAsset
	Cursor spi.CatalogCursor
}

// ReadArtifactCatalog groups visible assets into components when requested.
// Candidates and grants use one read snapshot. Group members only appear when
// the caller has independent access to the repository that owns the asset.
func (k *Kernel) ReadArtifactCatalog(ctx context.Context, actor domain.Principal, q spi.CatalogQuery, limit int, match func(spi.CatalogAsset) bool) ([]CatalogItem, error) {
	store, ok := k.store.(spi.ArtifactCatalogStore)
	if !ok || limit < 1 || limit > 201 {
		return nil, domain.InvalidState("artifact catalog unavailable")
	}
	items := make([]CatalogItem, 0, limit)
	err := k.withReadSnapshot(ctx, func(ctx context.Context) error {
		repos, err := k.catalogRepositories(ctx, q)
		if err != nil {
			return err
		}
		ctx, err = k.directoryContext(ctx, actor, repos)
		if err != nil {
			return err
		}
		type scope struct {
			repo  domain.Repository
			check func(auth.ResourceScope) bool
			full  bool
		}
		scopes := make(map[domain.RepoID]scope, len(repos))
		ids := make([]domain.RepoID, 0, len(repos))
		for _, repo := range repos {
			if !repo.Online || q.Format != "" && q.Format != repo.Format {
				continue
			}
			check, err := k.auth.RepositoryAccess(ctx, actor, repo, domain.PermRead)
			if domain.IsCode(err, domain.ErrCodeUnauthorized) || domain.IsCode(err, domain.ErrCodeForbidden) {
				continue
			}
			if err != nil {
				return err
			}
			if check(auth.ResourceScope{RepoDiscoveryOnly: true}) {
				scopes[repo.ID] = scope{repo, check, check(auth.ResourceScope{})}
				ids = append(ids, repo.ID)
			}
		}
		return store.WalkArtifactCatalog(ctx, ids, q, func(hit spi.CatalogAsset) bool {
			if match != nil && !match(hit) {
				return true
			}
			s := scopes[hit.Repository.ID]
			var coordinate *spi.Coordinate
			if hit.ArtifactID != nil {
				coordinate = &spi.Coordinate{Namespace: hit.Namespace, Name: hit.Name, Version: hit.Version}
			}
			if s.check == nil || !s.full && !s.check(k.storedAssetScope(s.repo, hit.Asset.Path, coordinate)) {
				return true
			}
			n := len(items)
			if q.Components && n > 0 && items[n-1].Cursor == hit.Cursor {
				items[n-1].Assets = append(items[n-1].Assets, hit)
				return true
			}
			if n == limit {
				return false
			}
			if hit.ArtifactID == nil {
				hit.Name = hit.Asset.Path
			}
			items = append(items, CatalogItem{Assets: []spi.CatalogAsset{hit}, Cursor: hit.Cursor})
			return true
		})
	})
	return items, err
}

func (k *Kernel) catalogRepositories(ctx context.Context, q spi.CatalogQuery) ([]domain.Repository, error) {
	if q.RepoID.IsZero() && q.Repository == "" {
		return k.store.ListRepositories(ctx, q.Format, "")
	}
	var repo domain.Repository
	var err error
	if !q.RepoID.IsZero() {
		repo, err = k.store.GetRepository(ctx, q.RepoID)
	} else {
		repo, err = k.store.GetRepositoryByName(ctx, q.Repository)
	}
	if err != nil {
		return nil, err
	}
	return []domain.Repository{repo}, nil
}

func (k *Kernel) CheckCatalogHealth(ctx context.Context) error {
	if k.CheckReadiness(ctx, "").Status != "ready" {
		return domain.StorageError("service unavailable", nil)
	}
	return nil
}

func (k *Kernel) CatalogDownloadPath(hit spi.CatalogAsset) string {
	repo := domain.Repository{ID: hit.Repository.ID, Name: hit.Repository.Name, Format: hit.Repository.Format, Type: hit.Repository.Type}
	var artifact *domain.Artifact
	if hit.ArtifactID != nil {
		artifact = &domain.Artifact{ID: *hit.ArtifactID, Namespace: hit.Namespace, Name: hit.Name, Version: hit.Version}
	}
	return k.AssetDownloadPath(repo, hit.Asset, artifact)
}

func (k *Kernel) AuthorizeCatalogDownload(ctx context.Context, hit spi.CatalogAsset) error {
	repo, err := k.store.GetRepository(ctx, hit.Repository.ID)
	if err != nil {
		return err
	}
	a, err := spi.CheckDownloadAllowed(k.ProtocolAssetContext(ctx, repo, hit.Asset.Path), k, repo, hit.Asset.Path)
	if err == nil && a.ID != hit.Asset.ID {
		return domain.NotFound("asset no longer exists")
	}
	return err
}

func (k *Kernel) DeleteCatalogAsset(ctx context.Context, actor domain.Principal, repo domain.RepoID, selection spi.AssetSelection, component bool) error {
	action, id := "asset.delete", selection.AssetID.String()
	if component {
		action = "component.delete"
		if !selection.ArtifactID.IsZero() {
			id = selection.ArtifactID.String()
		}
	}
	_, err := k.deleteSelectedAssets(ctx, actor, repo, selection, action, id, DirectoryReview{})
	return err
}

// CatalogUploadRepository permits upload processing only after a repository-level
// write grant. The runtime checks the exact path and coordinate for each asset.
func (k *Kernel) CatalogUploadRepository(ctx context.Context, name string) (domain.Repository, error) {
	repo, err := k.store.GetRepositoryByName(ctx, name)
	if err != nil {
		return repo, err
	}
	actor := auth.PrincipalFrom(ctx)
	if err := k.auth.AuthorizeRepositoryScope(ctx, actor, repo, domain.PermWrite, auth.ResourceScope{DeferWriteToPutAsset: true}); err != nil {
		return repo, err
	}
	if repo.Type != domain.RepoTypeHosted {
		return repo, domain.InvalidState("component upload requires a hosted repository")
	}
	return repo, repo.CheckWrite()
}

// UploadCatalogFiles delegates parsing and validation to the registered format
// and uses the same atomic publication and content-addressed storage as clients.
func (k *Kernel) UploadCatalogFiles(ctx context.Context, repo domain.Repository, files []spi.PutAssetRequest) error {
	driver, ok := k.formats.Get(repo.Format)
	if !ok {
		return domain.UnsupportedFormat(repo.Format)
	}
	ctx = k.ProtocolDiscoveryContext(ctx)
	return k.WithPublication(ctx, repo.ID, func(ctx context.Context) error {
		fresh, err := k.store.GetRepository(ctx, repo.ID)
		if err != nil {
			return err
		}
		if fresh.Type != domain.RepoTypeHosted {
			return domain.InvalidState("component upload requires a hosted repository")
		}
		paths := make(map[string]bool, len(files))
		for _, req := range files {
			if !auth.ValidResourcePath(req.RelPath) || req.RelPath == "" || path.IsAbs(req.RelPath) {
				return domain.InvalidInput("invalid component asset path")
			}
			clean, coord, err := driver.ParsePath(req.RelPath)
			if err != nil {
				return err
			}
			if !auth.ValidResourcePath(clean) || paths[clean] {
				return domain.InvalidInput("invalid or duplicate component asset path")
			}
			paths[clean] = true
			if req.Coordinate == nil {
				req.Coordinate = coord
			}
			req.Repository, req.RelPath = fresh, clean
			if _, err := k.PutAsset(ctx, req); err != nil {
				return err
			}
		}
		return nil
	})
}

func (k *Kernel) UploadCatalogPackage(ctx context.Context, repo domain.Repository, file spi.PutAssetRequest) error {
	driver, ok := k.formats.Get(repo.Format)
	if !ok {
		return domain.UnsupportedFormat(repo.Format)
	}
	uploader, ok := driver.(spi.ComponentArchiveUploader)
	if !ok {
		return domain.UnsupportedFormat(repo.Format)
	}
	if !auth.ValidResourcePath(file.RelPath) || file.RelPath == "" || path.Base(file.RelPath) != file.RelPath {
		return domain.InvalidInput("invalid package filename")
	}
	return uploader.UploadComponentArchive(k.ProtocolDiscoveryContext(ctx), k, repo, k.BaseURL(), file)
}
