package httpapi

import (
	"context"
	"net/http"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

func (s *Server) registerGrantBatch() {
	huma.Register(s.humaAPI, huma.Operation{OperationID: "batchRepositoryGrants", Method: http.MethodPost, Path: "/api/v1/repository-grants/batch", Tags: []string{"Identity"}, Summary: "Preview or atomically change matching direct grants across repositories (admin only)"}, func(ctx context.Context, input *struct {
		Body api.RepositoryGrantBatchRequest
	}) (*struct{ Body api.RepositoryGrantBatch }, error) {
		actor := auth.PrincipalFrom(ctx)
		if err := auth.RequireAdmin(actor); err != nil {
			return nil, toAPIError(ctx, err)
		}
		req := input.Body
		batch, err := parseGrantBatch(req)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		rows, err := s.kernel.ReviewRepositoryGrants(ctx, actor, batch, req.Mode == "apply")
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		out := api.RepositoryGrantBatch{Total: len(rows), PathPrefix: batch.PathPrefix, Items: make([]api.GrantDifference, 0, len(rows))}
		for _, r := range rows {
			item := api.GrantDifference{ActiveAccounts: r.ActiveAccounts, ChangedAccounts: r.ChangedAccounts, RemainingAccounts: r.RemainingAccounts, ImpactRevision: r.ImpactRevision, RepoID: r.RepoID.String(), RepoName: r.RepoName, Before: string(r.Before), After: req.Permission}
			if !r.GrantID.IsZero() {
				item.GrantID = r.GrantID.String()
			}
			if item.Before == "" {
				item.Before = "none"
			}
			if item.Before != item.After {
				out.Changed++
			}
			out.Items = append(out.Items, item)
		}
		return &struct{ Body api.RepositoryGrantBatch }{out}, nil
	})
}

func parseGrantBatch(req api.RepositoryGrantBatchRequest) (domain.GrantBatch, error) {
	var b domain.GrantBatch
	grant, err := parseGrantInput(domain.RepoID{}, api.UpsertGrantRequest{SelectorID: req.SelectorID, UserID: req.UserID, TeamID: req.TeamID, Permission: req.Permission, PathPrefix: req.PathPrefix})
	if err != nil {
		return b, err
	}
	b.SelectorID = grant.SelectorID
	b.UserID, b.TeamID, b.PathPrefix = grant.UserID, grant.TeamID, req.PathPrefix
	if req.Permission != "none" {
		b.Permission = grant.Permission
	}
	seen := make(map[domain.RepoID]bool)
	for _, t := range req.Targets {
		id, err := domain.ParseRepoID(t.RepoID)
		if err != nil || id.IsZero() || seen[id] {
			return b, domain.InvalidInput("select distinct repositories")
		}
		seen[id] = true
		row := domain.GrantReview{RepoID: id, ImpactRevision: t.ImpactRevision}
		if req.Mode == "apply" {
			if t.Before == "none" {
				if t.GrantID != "" {
					return b, domain.InvalidInput("unexpected grant id")
				}
			} else {
				row.Before = domain.Permission(t.Before)
				row.GrantID, err = domain.ParseGrantID(t.GrantID)
				if err != nil || row.GrantID.IsZero() || !row.Before.Valid() {
					return b, domain.InvalidInput("apply requires the reviewed grant id and permission")
				}
			}
		}
		b.Targets = append(b.Targets, row)
	}
	return b, nil
}
