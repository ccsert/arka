package httpapi

import (
	"context"
	"net/http"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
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
		page, err := s.kernel.UserAccess(ctx, actor, id, in.Query, in.Path, in.Limit, in.Offset)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		out := api.UserRepositoryAccessList{Disabled: page.Disabled, Total: page.Total, Items: make([]api.UserRepositoryAccess, 0, len(page.Items))}
		for _, row := range page.Items {
			item := api.UserRepositoryAccess{RepoID: row.ID.String(), RepoName: row.Name, Writable: row.Writable}
			for _, source := range row.Sources {
				item.Sources = append(item.Sources, api.RepositoryAccessSource{Kind: source.Kind, Team: source.Team, Permission: string(source.Permission), PathPrefix: source.Prefix, Selector: source.Selector})
			}
			out.Items = append(out.Items, item)
		}
		return &struct{ Body api.UserRepositoryAccessList }{out}, nil
	})
}
