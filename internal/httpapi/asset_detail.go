package httpapi

import (
	"context"
	"path"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/pkg/api"
)

type assetDetailOutput struct{ Body api.AssetDetailResponse }

func (s *Server) getRepositoryAssetDetail(ctx context.Context, in *api.AssetDetailInput) (*assetDetailOutput, error) {
	id, err := domain.ParseRepoID(in.ID)
	if err != nil {
		return nil, toAPIError(ctx, domain.InvalidInput("invalid repository id"))
	}
	var out api.AssetDetailResponse
	load := func(ctx context.Context) error {
		var err error
		out, err = s.loadRepositoryAssetDetail(ctx, id, in.Path)
		return err
	}
	if snapshots, ok := s.kernel.Store().(interface {
		WithReadSnapshot(context.Context, func(context.Context) error) error
	}); ok {
		err = snapshots.WithReadSnapshot(ctx, load)
	} else {
		err = load(ctx)
	}
	if err != nil {
		return nil, toAPIError(ctx, err)
	}
	return &assetDetailOutput{Body: out}, nil
}

func (s *Server) loadRepositoryAssetDetail(ctx context.Context, id domain.RepoID, relPath string) (api.AssetDetailResponse, error) {
	store := s.kernel.Store()
	repo, err := store.GetRepository(ctx, id)
	if err != nil {
		return api.AssetDetailResponse{}, err
	}
	principal := auth.PrincipalFrom(ctx)
	check, err := s.kernel.Auth().RepositoryAccess(ctx, principal, repo, domain.PermRead)
	if err != nil {
		return api.AssetDetailResponse{}, err
	}
	if !check(s.kernel.AssetScope(repo, relPath, nil)) {
		return api.AssetDetailResponse{}, domain.Forbidden("insufficient repository permission")
	}
	ownerRepo, ownerCheck, asset, err := s.resolveAssetDetailTarget(ctx, repo, principal, check, relPath)
	if err != nil {
		return api.AssetDetailResponse{}, err
	}
	base := s.kernel.BaseURL()
	out := api.AssetDetailResponse{
		Asset: s.mapAsset(base, repo, asset), RepoName: repo.Name, Format: repo.Format, RepoType: string(repo.Type),
		Filename:      path.Base(asset.Path),
		SiblingAssets: []api.Asset{}, Security: &api.AssetSecuritySummary{},
	}
	var artifact *domain.Artifact
	if asset.ArtifactID != nil {
		a, err := store.GetArtifactByID(ctx, ownerRepo.ID, *asset.ArtifactID)
		if err != nil {
			return api.AssetDetailResponse{}, err
		}
		if !check(auth.ResourceScope{}) || !ownerCheck(auth.ResourceScope{}) {
			a.Attributes = nil
			a.UpdatedAt = asset.UpdatedAt
			a.CreatedAt = asset.CreatedAt
		}
		if len(asset.VariantAttributes) > 0 {
			a.Attributes = []byte(asset.VariantAttributes)
		} else if s.presentation(repo.Format).FileAttributes {
			a.Attributes = nil
			if driver, ok := s.kernel.Formats().Get(repo.Format); ok {
				if _, coord, err := driver.ParsePath(asset.Path); err == nil && coord != nil {
					a.Attributes = coord.VariantAttributes
				}
			}
		}
		artifact = &a
		mapped := mapArtifact(a)
		out.Artifact = &mapped
		facts := s.kernel.AssetFacts(ctx, ownerRepo, asset, a, ownerCheck)
		out.Aliases, out.Withdrawn = facts.Aliases, facts.Withdrawn
		out.RequiredSDK, out.DependencyNames = facts.RequiredSDK, facts.DependencyNames
		siblings, err := store.ListAssetsByArtifact(ctx, ownerRepo.ID, a.ID)
		if err != nil {
			return api.AssetDetailResponse{}, err
		}
		for _, sibling := range siblings {
			if sibling.ID != asset.ID &&
				check(s.kernel.AssetScope(repo, sibling.Path, nil)) &&
				ownerCheck(s.kernel.AssetScope(ownerRepo, sibling.Path, nil)) {
				view := s.mapAsset(base, repo, sibling)
				view.DownloadURL = base + s.kernel.AssetDownloadPath(repo, sibling, artifact)
				out.SiblingAssets = append(out.SiblingAssets, view)
			}
		}
	}
	out.DownloadPath = s.kernel.AssetDownloadPath(repo, asset, artifact)
	out.Asset.DownloadURL = base + out.DownloadPath
	for _, snippet := range s.kernel.AssetUsageSnippets(repo, asset, artifact) {
		out.UsageSnippets = append(out.UsageSnippets, api.ClientSnippet(snippet))
	}
	if s.securityService != nil && principal.Authenticated {
		summary, err := s.securityService.AssetSummary(ctx, repo, asset)
		if err != nil {
			return api.AssetDetailResponse{}, err
		}
		view := api.AssetSecuritySummary{LatestScanStatus: summary.LatestScanStatus, CriticalCount: summary.CriticalCount,
			HighCount: summary.HighCount, MediumCount: summary.MediumCount, LowCount: summary.LowCount,
			SBOMCount: summary.SBOMCount, VerifiedSignatures: summary.VerifiedSignatures,
			Quarantined: summary.Quarantined, QuarantineReason: summary.QuarantineReason}
		if summary.License != nil {
			license := mapLicenseAssessment(*summary.License)
			view.License = &license
		}
		out.Security = &view
	}
	return out, nil
}

func (s *Server) resolveAssetDetailTarget(
	ctx context.Context,
	repo domain.Repository,
	principal domain.Principal,
	check func(auth.ResourceScope) bool,
	relPath string,
) (domain.Repository, func(auth.ResourceScope) bool, domain.Asset, error) {
	store := s.kernel.Store()
	if repo.Type != domain.RepoTypeGroup {
		asset, err := store.GetAssetByPath(ctx, repo.ID, relPath)
		return repo, check, asset, err
	}
	members, err := s.kernel.ResolveGroupMembers(s.kernel.ProtocolAssetContext(ctx, repo, relPath), repo, principal)
	if err != nil {
		return domain.Repository{}, nil, domain.Asset{}, err
	}
	for _, member := range members {
		memberCheck, err := s.kernel.Auth().RepositoryAccess(ctx, principal, member, domain.PermRead)
		if err != nil {
			if domain.IsCode(err, domain.ErrCodeForbidden) || domain.IsCode(err, domain.ErrCodeUnauthorized) {
				continue
			}
			return domain.Repository{}, nil, domain.Asset{}, err
		}
		if !memberCheck(s.kernel.AssetScope(member, relPath, nil)) {
			continue
		}
		asset, err := store.GetAssetByPath(ctx, member.ID, relPath)
		if domain.IsCode(err, domain.ErrCodeNotFound) {
			continue
		}
		if err != nil {
			return domain.Repository{}, nil, domain.Asset{}, err
		}
		return member, memberCheck, asset, nil
	}
	return domain.Repository{}, nil, domain.Asset{}, domain.NotFound("asset not found")
}

func mapArtifact(a domain.Artifact) api.Artifact {
	return api.Artifact{
		ID: a.ID.String(), RepoID: a.RepoID.String(), Namespace: a.Namespace, Name: a.Name,
		Version: a.Version, Attributes: a.Attributes, CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt,
	}
}

func (s *Server) mapAsset(base string, repo domain.Repository, a domain.Asset) api.Asset {
	var artifactID *string
	if a.ArtifactID != nil {
		id := a.ArtifactID.String()
		artifactID = &id
	}
	return api.Asset{
		Role: string(s.presentation(repo.Format).Role(a.Path, a.RoleOverride)),
		ID:   a.ID.String(), RepoID: a.RepoID.String(), ArtifactID: artifactID, Path: a.Path,
		DownloadURL: base + s.kernel.AssetDownloadPath(repo, a, nil), ContentType: a.ContentType, SizeBytes: a.SizeBytes,
		SHA256: a.SHA256, SHA512: a.SHA512, SHA1: a.SHA1, MD5: a.MD5,
		Uploader: a.Uploader, UploaderIP: a.UploaderIP, Origin: a.Origin,
		DownloadCount: a.DownloadCount, LastDownloadedAt: a.LastDownloadedAt,
		UpstreamETag: a.UpstreamETag, CachedAt: a.CachedAt, CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt,
	}
}

func (s *Server) presentation(format string) spi.CatalogPresentation {
	if registry := s.kernel.Formats(); registry != nil {
		driver, _ := registry.Get(format)
		return spi.PresentationFor(driver)
	}
	return spi.CatalogPresentation{}
}

func (s *Server) visiblePaths(repo domain.Repository, check func(auth.ResourceScope) bool) func(string) bool {
	if check(auth.ResourceScope{}) {
		return nil
	}
	return func(path string) bool { return check(s.kernel.AssetScope(repo, path, nil)) }
}
