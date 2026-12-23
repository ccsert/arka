package httpapi

import (
	"context"
	"net/http"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

func (s *Server) registerRetentionHolds(path string) {
	huma.Register(s.humaAPI, huma.Operation{OperationID: "listRetentionHolds", Method: http.MethodGet, Path: path, Summary: "List file holds and upcoming expirations (admin only)", Tags: []string{"Retention"}}, func(ctx context.Context, in *struct {
		RetentionHistoryInput
		Path string `query:"path" doc:"Optional exact stored path"`
	}) (*struct{ Body api.RetentionHoldList }, error) {
		_, repo, err := s.retentionOperations(ctx, in.ID)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		if s.retention == nil {
			return nil, toAPIError(ctx, domain.InvalidState("retention unavailable"))
		}
		page, err := s.retention.ListHolds(ctx, auth.PrincipalFrom(ctx), repo, in.Path, in.Limit, in.Offset)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		out := api.RetentionHoldList{Total: page.Total, Expiring: page.Expiring, Items: make([]api.RetentionHold, 0, len(page.Items))}
		for _, h := range page.Items {
			out.Items = append(out.Items, api.RetentionHold{RetentionHoldTarget: api.RetentionHoldTarget(h.RetentionHoldTarget), State: h.State, UpdatedAt: h.UpdatedAt, ExpiresAt: h.ExpiresAt})
		}
		return &struct{ Body api.RetentionHoldList }{out}, nil
	})
	huma.Register(s.humaAPI, huma.Operation{OperationID: "changeRetentionHolds", Method: http.MethodPut, Path: path, Summary: "Protect or release reviewed files atomically for retention only (admin only)", DefaultStatus: http.StatusNoContent, Tags: []string{"Retention"}}, func(ctx context.Context, in *struct {
		ID   string `path:"id" format:"uuid"`
		Body api.ChangeRetentionHoldsRequest
	}) (*struct{}, error) {
		_, repo, err := s.retentionOperations(ctx, in.ID)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		if s.retention == nil {
			return nil, toAPIError(ctx, domain.InvalidState("retention unavailable"))
		}
		c := domain.RetentionHoldChange{RepoID: repo, ExtendOnly: in.Body.ExtendOnly, Release: in.Body.Action == "release", Days: in.Body.Days}
		if in.Body.Duplicates != nil {
			c.Duplicates, err = duplicateFilter(in.Body.Duplicates)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
		}
		for _, t := range in.Body.Targets {
			c.Targets = append(c.Targets, domain.RetentionHoldTarget(t))
		}
		if err := s.retention.ChangeHolds(ctx, auth.PrincipalFrom(ctx), c); err != nil {
			return nil, toAPIError(ctx, err)
		}
		s.recordPrincipalAudit(ctx, "retention.holds", "repository", in.ID, "success", in.Body)
		return &struct{}{}, nil
	})
}
