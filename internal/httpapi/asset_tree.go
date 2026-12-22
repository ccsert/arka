package httpapi

import (
	"context"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/htmlview"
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
	var tree core.RepositoryTree
	var group core.GroupTree
	if input.MergeMembers {
		if input.IncludeEvidence || input.Order == "version" || input.Focus != "" {
			return nil, toAPIError(ctx, domain.InvalidInput("merged group directories require path order without focus or evidence"))
		}
		group, err = s.kernel.BrowseGroupTree(ctx, principal, id, input.Prefix, input.Limit, input.Cursor)
		tree = group.RepositoryTree
	} else {
		tree, err = s.kernel.BrowseRepositoryTreeOrdered(ctx, principal, id, input.Prefix, input.Limit, input.Cursor, input.Order == "version", input.Focus)
	}
	if err != nil {
		return nil, toAPIError(ctx, err)
	}
	response := api.AssetTreeResponse{
		Merged: group.Merged, HasProxy: group.HasProxy,
		HTMLReports: htmlview.Supported(s.kernel, tree.Repository),
		Prefix:      tree.Prefix, TotalEntries: tree.Page.TotalEntries,
		HasMore: tree.Page.HasMore, NextCursor: tree.Page.NextCursor,
		Directories: make([]api.AssetTreeDirectory, 0),
		Files:       make([]api.Asset, 0),
	}
	if input.IncludeMembers && tree.Repository.Type == domain.RepoTypeGroup {
		members := group.Members
		if !input.MergeMembers {
			members, err = htmlview.Members(ctx, s.kernel, tree.Repository)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
		}
		for _, member := range members {
			response.Members = append(response.Members, api.AssetTreeMember{ID: member.ID.String(), Name: member.Name})
		}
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
		} else if group.Merged {
			a := entry.Asset
			response.GroupFiles = append(response.GroupFiles, api.GroupTreeFile{
				Path: a.Path, Source: entry.Source, OtherSources: entry.OtherSources, SizeBytes: a.SizeBytes, UpdatedAt: a.UpdatedAt,
				DownloadPath: s.kernel.AssetDownloadPath(tree.Repository, a, nil),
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

type reportOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         api.HTMLReport
}

func (s *Server) getRepositoryHTMLReport(ctx context.Context, in *api.AssetDetailInput) (*reportOutput, error) {
	id, err := domain.ParseRepoID(in.ID)
	if err != nil {
		return nil, toAPIError(ctx, domain.InvalidInput("invalid repository id"))
	}
	repo, err := s.kernel.Store().GetRepository(ctx, id)
	if err != nil {
		return nil, toAPIError(ctx, err)
	}
	report, err := htmlview.Read(ctx, s.kernel, repo, in.Path, true)
	if err != nil {
		return nil, toAPIError(ctx, err)
	}
	return &reportOutput{CacheControl: "private, no-store", Body: api.HTMLReport{Path: in.Path, SHA256: report.SHA256, Fragment: string(report.Fragment)}}, nil
}
