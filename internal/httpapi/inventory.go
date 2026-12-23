package httpapi

import (
	"context"
	"encoding/hex"
	"net/http"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/htmlview"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

func (s *Server) registerInventoryRoutes() {
	s.registerReportSettings()
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "reviewAssets", Method: http.MethodGet, Path: "/api/v1/asset-review",
		Summary: "Review expiring holds, idle files, duplicate content or large files across repositories (admin only)", Tags: []string{"Artifacts"},
	}, func(ctx context.Context, in *api.AssetReviewInput) (*struct{ Body api.AssetReviewList }, error) {
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		store, ok := s.kernel.Store().(spi.AssetReviewStore)
		if !ok {
			return nil, toAPIError(ctx, domain.InvalidState("asset review unavailable"))
		}
		f := domain.AssetReviewFilter{IncludeRevision: in.IncludeRevision, View: in.View, Query: in.Query, Days: in.Days, MinBytes: in.MinBytes, Limit: in.Limit, Offset: in.Offset}
		if in.RepoID != "" {
			id, err := domain.ParseRepoID(in.RepoID)
			if err != nil || id.IsZero() {
				return nil, toAPIError(ctx, domain.InvalidInput("invalid repository id"))
			}
			f.RepoID = &id
		}
		if in.SHA256 != "" {
			if _, err := hex.DecodeString(in.SHA256); err != nil || len(in.SHA256) != 64 {
				return nil, toAPIError(ctx, domain.InvalidInput("invalid SHA-256 digest"))
			}
			f.SHA256 = strings.ToLower(in.SHA256)
		}
		page, err := store.ReviewAssets(ctx, f)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		out := api.AssetReviewList{Items: make([]api.ReviewedAsset, 0, len(page.Items)), Total: page.Total, Revision: page.Revision}
		for _, r := range page.Items {
			out.Items = append(out.Items, api.ReviewedAsset{RepoID: r.RepoID.String(), RepoName: r.RepoName, Path: r.Path, SHA256: r.SHA256, SizeBytes: r.SizeBytes, Copies: r.Copies, LastDownloadedAt: r.LastDownloadedAt, UpdatedAt: r.UpdatedAt, HoldRevision: r.HoldRevision, Held: r.Held, HeldUntil: r.HeldUntil})
		}
		return &struct{ Body api.AssetReviewList }{out}, nil
	})
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "reviewAssetSpace", Method: http.MethodPost, Path: "/api/v1/asset-review/space",
		Summary: "Estimate storage referenced by reviewed files without modifying them (admin only)", Tags: []string{"Artifacts"},
	}, func(ctx context.Context, in *struct{ Body api.ReviewSpaceRequest }) (*struct{ Body api.ReviewSpaceResult }, error) {
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		store, ok := s.kernel.Store().(spi.AssetReviewStore)
		if !ok {
			return nil, toAPIError(ctx, domain.InvalidState("asset review unavailable"))
		}
		if in.Body.Duplicates != nil {
			if len(in.Body.Targets) > 0 {
				return nil, toAPIError(ctx, domain.InvalidInput("select targets or a duplicate filter"))
			}
			d, err := duplicateFilter(in.Body.Duplicates)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			page, err := store.ReviewDuplicateSpace(ctx, *d, in.Body.Offset)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			groups := &api.ReviewedRepositoryList{Total: len(page.Groups)}
			for _, g := range page.Groups {
				groups.Items = append(groups.Items, api.ReviewedRepository{RepoID: g.RepoID.String(), RepoName: g.Name, Paths: g.Paths, Permanent: g.Permanent, LatestExpiry: g.LatestExpiry, Revision: g.Revision})
			}
			out := api.ReviewSpaceResult{Repositories: groups, Total: page.Total, LogicalBytes: page.LogicalBytes, RegisteredBytes: page.RegisteredBytes, ExclusiveBytes: page.ExclusiveBytes}
			for _, o := range page.Objects {
				out.Items = append(out.Items, reviewedObject(o))
			}
			return &struct{ Body api.ReviewSpaceResult }{out}, nil
		}
		if in.Body.Offset != 0 {
			return nil, toAPIError(ctx, domain.InvalidInput("offset requires a duplicate selection"))
		}
		targets := make([]domain.ReviewTarget, 0, len(in.Body.Targets))
		for _, t := range in.Body.Targets {
			id, err := domain.ParseRepoID(t.RepoID)
			if err != nil || id.IsZero() || !auth.ValidResourcePath(t.Path) || strings.HasPrefix(t.Path, "/") {
				return nil, toAPIError(ctx, domain.InvalidInput("invalid repository or file path"))
			}
			targets = append(targets, domain.ReviewTarget{RepoID: id, Path: t.Path, SHA256: t.SHA256, HoldRevision: t.HoldRevision})
		}
		objects, err := store.ReviewSpace(ctx, targets)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		out := api.ReviewSpaceResult{Total: len(objects)}
		for _, o := range objects {
			out.LogicalBytes += o.LogicalBytes
			out.RegisteredBytes += o.Bytes
			if o.State == "exclusive" {
				out.ExclusiveBytes += o.Bytes
			}
			out.Items = append(out.Items, reviewedObject(o))
		}
		return &struct{ Body api.ReviewSpaceResult }{out}, nil
	})
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "listRepositoryReports", Method: http.MethodGet, Path: "/api/v1/repositories/{id}/reports",
		Summary: "Find authorized HTML reports across directories, newest first", Tags: []string{"Artifacts"},
	}, func(ctx context.Context, in *api.RepositoryReportInput) (*struct{ Body api.RepositoryReportList }, error) {
		id, err := domain.ParseRepoID(in.ID)
		if err != nil || id.IsZero() {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid repository id"))
		}
		for _, path := range in.Paths {
			if path == "" || !auth.ValidResourcePath(path) || strings.HasPrefix(path, "/") {
				return nil, toAPIError(ctx, domain.InvalidInput("use repository-relative report paths"))
			}
		}
		if strings.Contains(in.Filename, "/") || !auth.ValidResourcePath(in.Filename) {
			return nil, toAPIError(ctx, domain.InvalidInput("use a filename without directories"))
		}
		actor := auth.PrincipalFrom(ctx)
		repo, err := s.kernel.Store().GetRepository(ctx, id)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		if err := s.kernel.Auth().AuthorizeRepositoryScope(ctx, actor, repo, domain.PermRead, auth.ResourceScope{RepoDiscoveryOnly: true}); err != nil {
			return nil, toAPIError(ctx, err)
		}
		if !htmlview.Supported(s.kernel, repo) {
			return nil, toAPIError(ctx, domain.InvalidInput("HTML reports unavailable for this repository"))
		}
		filter := &spi.StoredFileFilter{Repository: id, Paths: in.Paths, Contains: in.Query, Filename: in.Filename, Suffixes: []string{".html", ".htm"}}
		page, err := s.kernel.SearchAssetPage(ctx, actor, core.SearchAssetsQuery{
			Repository: id.String(), Limit: in.Limit, Offset: in.Offset, AssetSearchFilters: spi.AssetSearchFilters{Files: filter},
		})
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		out := api.RepositoryReportList{Total: page.Total, Items: make([]api.RepositoryReport, 0, len(page.Items))}
		for _, m := range page.Items {
			a := m.Asset
			if a.RepoID != id || !htmlview.IsReport(a.Path) {
				return nil, toAPIError(ctx, domain.InvalidState("unexpected report search result"))
			}
			out.Items = append(out.Items, api.RepositoryReport{Path: a.Path, SizeBytes: a.SizeBytes, UpdatedAt: a.UpdatedAt, Previewable: a.SizeBytes <= htmlview.MaxBytes})
		}
		return &struct{ Body api.RepositoryReportList }{out}, nil
	})
}

func reviewedObject(o domain.ReviewedObject) api.ReviewedObject {
	return api.ReviewedObject{PoolID: o.PoolID.String(), PoolName: o.PoolName, SHA256: o.SHA256, State: o.State, Selected: o.Selected, References: o.References, Bytes: o.Bytes}
}

func duplicateFilter(in *api.DuplicateSelection) (*domain.DuplicateSelection, error) {
	d := &domain.DuplicateSelection{Query: in.Query, SHA256: in.SHA256, Total: in.Total, Revision: in.Revision}
	if in.RepoID != "" {
		id, err := domain.ParseRepoID(in.RepoID)
		if err != nil || id.IsZero() {
			return nil, domain.InvalidInput("invalid repository id")
		}
		d.RepoID = &id
	}
	return d, nil
}
