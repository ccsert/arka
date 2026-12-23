package httpapi

import (
	"context"
	"net/http"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

func (s *Server) registerUserAccess() {
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "getUserRepositoryAccess", Method: http.MethodGet, Path: "/api/v1/users/{id}/repository-access",
		Summary: "Explain online repository access and matching grant sources for an account (admin only)", Tags: []string{"Users"},
	}, func(ctx context.Context, in *api.UserRepositoryAccessInput) (*struct{ Body api.UserRepositoryAccessList }, error) {
		actor := auth.PrincipalFrom(ctx)
		if err := auth.RequireAdmin(actor); err != nil {
			return nil, toAPIError(ctx, err)
		}
		id, err := domain.ParseUserID(in.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid user id"))
		}
		page, err := s.kernel.UserAccess(ctx, actor, id, in.Query, in.Path, in.Limit, in.Offset, in.AssignedOnly)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		out := api.UserRepositoryAccessList{PublicOnly: page.PublicOnly, Disabled: page.Disabled, Total: page.Total, Items: make([]api.UserRepositoryAccess, 0, len(page.Items))}
		for _, row := range page.Items {
			item := api.UserRepositoryAccess{RepoID: row.ID.String(), RepoName: row.Name, Writable: row.Writable}
			for _, source := range row.Sources {
				mapped := api.RepositoryAccessSource{Kind: source.Kind, Team: source.Team, Permission: string(source.Permission), PathPrefix: source.Prefix, Selector: source.Selector}
				if !source.GrantID.IsZero() {
					mapped.GrantID = source.GrantID.String()
				}
				if source.SelectorID != nil {
					mapped.SelectorID = source.SelectorID.String()
				}
				item.Sources = append(item.Sources, mapped)
			}
			out.Items = append(out.Items, item)
		}
		return &struct{ Body api.UserRepositoryAccessList }{out}, nil
	})
}

func (s *Server) registerAccessReview() {
	huma.Register(s.humaAPI, huma.Operation{OperationID: "reviewAccess", Method: http.MethodGet, Path: "/api/v1/access-review", Tags: []string{"Identity"}, Summary: "Review overlapping direct grants, broad permissions and accounts without recent activity evidence (admin only)"}, func(ctx context.Context, in *api.AccessReviewInput) (*struct{ Body api.AccessReviewList }, error) {
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		store, ok := s.kernel.Store().(spi.AccessReviewStore)
		if !ok {
			return nil, toAPIError(ctx, domain.InvalidState("access review unavailable"))
		}
		rows, total, err := store.ReviewAccess(ctx, in.Kind, in.Days, in.Limit, in.Offset)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		out := api.AccessReviewList{Items: make([]api.AccessFinding, 0, len(rows)), Total: total}
		for _, r := range rows {
			f := api.AccessFinding{Subject: r.Subject, RepoName: r.RepoName, Permission: string(r.Permission), PathPrefix: r.Prefix, Selector: r.Selector, Reason: r.Reason, LastActivity: r.LastActivity}
			if r.SelectorID != nil {
				f.SelectorID = r.SelectorID.String()
			}
			if r.GrantID != nil {
				f.GrantID = r.GrantID.String()
			}
			if r.UserID != nil {
				f.UserID = r.UserID.String()
			}
			if r.TeamID != nil {
				f.TeamID = r.TeamID.String()
			}
			if r.RepoID != nil {
				f.RepoID = r.RepoID.String()
			}
			out.Items = append(out.Items, f)
		}
		return &struct{ Body api.AccessReviewList }{out}, nil
	})
}
