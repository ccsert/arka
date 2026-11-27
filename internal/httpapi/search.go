package httpapi

import (
	"context"
	"net/http"
	"net/url"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

func (s *Server) registerSearchRoutes() {
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "searchAssets",
		Method:      http.MethodGet,
		Path:        "/api/v1/search",
		Summary:     "Search assets across repositories",
		Tags:        []string{"Artifacts"},
	}, func(ctx context.Context, input *api.SearchAssetsInput) (*struct{ Body api.SearchAssetList }, error) {
		matches, total, err := s.kernel.SearchAssets(ctx, auth.PrincipalFrom(ctx), core.SearchAssetsQuery{
			AssetSearchFilters: spi.AssetSearchFilters{
				Query: input.Query, Namespace: input.Namespace, Name: input.Name, Version: input.Version,
				SHA256: input.SHA256, SHA1: input.SHA1, MD5: input.MD5,
			},
			Format: input.Format, Repository: input.Repo, Limit: input.Limit, Offset: input.Offset,
		})
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		items := make([]api.SearchAssetItem, 0, len(matches))
		for _, m := range matches {
			a, repo := m.Asset, m.Repository
			path := url.URL{Path: "/repository/" + repo.Name + "/" + a.Path}
			items = append(items, api.SearchAssetItem{
				AssetID: a.ID.String(), RepoID: repo.ID.String(), RepoName: repo.Name, Format: repo.Format, RepoType: string(repo.Type),
				Path: a.Path, ContentType: a.ContentType, SizeBytes: a.SizeBytes, SHA256: a.SHA256, SHA1: a.SHA1, MD5: a.MD5,
				Namespace: m.Namespace, Name: m.Name, Version: m.Version, DownloadPath: path.EscapedPath(),
				CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt,
			})
		}
		return &struct{ Body api.SearchAssetList }{Body: api.SearchAssetList{Items: items, Total: total}}, nil
	})
}
