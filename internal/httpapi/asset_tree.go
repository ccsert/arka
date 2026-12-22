package httpapi

import (
	"context"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/pkg/api"
)

func (s *Server) browseRepositoryTree(ctx context.Context, input *api.BrowseRepositoryTreeInput) (*struct{ Body api.AssetTreeResponse }, error) {
	id, err := domain.ParseRepoID(input.ID)
	if err != nil {
		return nil, toAPIError(ctx, domain.InvalidInput("invalid repository id"))
	}
	principal := auth.PrincipalFrom(ctx)
	if input.IncludeEvidence && !principal.Authenticated {
		return nil, toAPIError(ctx, domain.Unauthorized("authentication required"))
	}
	tree, err := s.kernel.BrowseRepositoryTreeOrdered(ctx, principal, id, input.Prefix, input.Limit, input.Cursor, input.Order == "version", input.Focus)
	if err != nil {
		return nil, toAPIError(ctx, err)
	}
	response := api.AssetTreeResponse{
		Prefix: tree.Prefix, TotalEntries: tree.Page.TotalEntries,
		HasMore: tree.Page.HasMore, NextCursor: tree.Page.NextCursor,
		Directories: make([]api.AssetTreeDirectory, 0),
		Files:       make([]api.Asset, 0),
	}
	for _, entry := range tree.Page.Entries {
		if name, ok := strings.CutPrefix(entry.Key, "d:"); ok {
			var compact string
			if entry.CompactName != "" {
				compact = tree.Prefix + entry.CompactName + "/"
			}
			response.Directories = append(response.Directories, api.AssetTreeDirectory{
				Name: name, CompactPrefix: compact, Prefix: tree.Prefix + name + "/", ItemCount: entry.ItemCount,
			})
		} else {
			response.Files = append(response.Files, s.mapAsset(s.kernel.BaseURL(), tree.Repository, entry.Asset))
		}
	}
	if entry := tree.Page.Focused; entry != nil {
		if name, ok := strings.CutPrefix(entry.Key, "d:"); ok {
			dir := api.AssetTreeDirectory{Name: name, Prefix: tree.Prefix + name + "/", ItemCount: entry.ItemCount}
			if entry.CompactName != "" {
				dir.CompactPrefix = tree.Prefix + entry.CompactName + "/"
			}
			response.FocusedDirectory = &dir
		} else {
			a := s.mapAsset(s.kernel.BaseURL(), tree.Repository, entry.Asset)
			response.FocusedFile = &a
		}
	}
	if input.IncludeEvidence {
		areas := response.Files
		if response.FocusedFile != nil {
			areas = append(append([]api.Asset{}, areas...), *response.FocusedFile)
		}
		response.Evidence, response.EvidenceUnavailable = s.assetEvidenceForPage(ctx, id, areas)
	}
	return &struct{ Body api.AssetTreeResponse }{Body: response}, nil
}
