package httpapi

import (
	"context"
	"net/http"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

func (s *Server) registerSearchRoutes() {
	s.registerInventoryRoutes()
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "searchAssets",
		Method:      http.MethodGet,
		Path:        "/api/v1/search",
		Summary:     "Search assets across repositories",
		Tags:        []string{"Artifacts"},
		Middlewares: huma.Middlewares{checkEmptyPropertyQuery},
	}, func(ctx context.Context, input *api.SearchAssetsInput) (*struct{ Body api.SearchAssetList }, error) {
		if input.CountMode == "exact" && input.Cursor != "" {
			return nil, toAPIError(ctx, domain.InvalidInput("exact search cannot be combined with cursor"))
		}
		properties, err := parsePropertyQuery(ctx, input.Property)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		bounded := input.CountMode == "bounded" || input.Cursor != ""
		page, err := s.kernel.SearchAssetPage(ctx, auth.PrincipalFrom(ctx), core.SearchAssetsQuery{
			AssetSearchFilters: spi.AssetSearchFilters{
				VersionFirst: input.Order == "version", Query: input.Query, Namespace: input.Namespace, Name: input.Name, Version: input.Version,
				SHA256: input.SHA256, SHA1: input.SHA1, MD5: input.MD5, Properties: properties,
			},
			PrimaryOnly: input.View == "primary", Format: input.Format, Repository: input.Repo, Limit: input.Limit, Offset: input.Offset, Cursor: input.Cursor, Bounded: bounded,
		})
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		items := make([]api.SearchAssetItem, 0, len(page.Items))
		for _, m := range page.Items {
			a, repo := m.Asset, m.Repository
			path := s.kernel.AssetDownloadPath(domain.Repository{ID: repo.ID, Name: repo.Name, Type: repo.Type, Format: repo.Format}, a, &domain.Artifact{Namespace: m.Namespace, Name: m.Name, Version: m.Version})
			items = append(items, api.SearchAssetItem{
				Role: string(s.presentation(repo.Format).Role(a.Path, a.RoleOverride)), AssetID: a.ID.String(), RepoID: repo.ID.String(), RepoName: repo.Name, Format: repo.Format, RepoType: string(repo.Type),
				Path: a.Path, ContentType: a.ContentType, SizeBytes: a.SizeBytes, SHA256: a.SHA256, SHA1: a.SHA1, MD5: a.MD5,
				Namespace: m.Namespace, Name: m.Name, Version: m.Version, DownloadPath: path,
				CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt,
			})
		}
		out := api.SearchAssetList{Items: items, Total: page.Total, NextCursor: page.NextCursor}
		if bounded {
			out.TotalExact = new(false)
		}
		return &struct{ Body api.SearchAssetList }{Body: out}, nil
	})
}
