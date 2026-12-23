package httpapi

import (
	"context"
	"net/http"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

func (s *Server) registerRecovery() {
	const path = "/api/v1/repositories/{id}/retention"
	huma.Register(s.humaAPI, huma.Operation{OperationID: "setRecoveryDays", Method: http.MethodPut, Path: path + "/recovery", Summary: "Protect future retention runs and reviewed deletions for 0 to 30 days (admin only)", Tags: []string{"Retention"}}, func(ctx context.Context, in *struct {
		ID   string `path:"id" format:"uuid"`
		Body api.SetRecoveryDaysRequest
	}) (*struct{ Body api.RetentionPolicy }, error) {
		_, repo, err := s.retentionOperations(ctx, in.ID)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		if err := s.kernel.SetRecoveryDays(ctx, auth.PrincipalFrom(ctx), repo, in.Body.ExpectedUpdatedAt, in.Body.Days); err != nil {
			return nil, toAPIError(ctx, err)
		}
		s.recordPrincipalAudit(ctx, "retention.recovery", "repository", in.ID, "success", in.Body)
		pol, err := s.enterprise.GetRetentionPolicyByRepo(ctx, repo)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		return s.retentionPolicyOutput(ctx, pol)
	})
	huma.Register(s.humaAPI, huma.Operation{OperationID: "restoreRetention", Method: http.MethodPost, Path: path + "/history/{planId}/restore", Summary: "Preview or confirm restoration of a protected deletion batch (admin only)", Tags: []string{"Retention"}}, func(ctx context.Context, in *struct {
		ID     string `path:"id" format:"uuid"`
		PlanID string `path:"planId" format:"uuid"`
		Body   api.RestoreRetentionRequest
	}) (*struct{ Body api.RestoreSummary }, error) {
		_, repo, err := s.retentionOperations(ctx, in.ID)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		plan, err := domain.ParseRetentionPlanID(in.PlanID)
		if err != nil || plan.IsZero() {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid plan id"))
		}
		req := domain.RestoreRequest{RepoID: repo, PlanID: plan}
		if in.Body.Action == "restore" {
			req.Token, err = domain.ParseRetentionPlanID(in.Body.Token)
			if err != nil || req.Token.IsZero() {
				return nil, toAPIError(ctx, domain.InvalidInput("a restore preview token is required"))
			}
		} else if in.Body.Action != "preview" || in.Body.Token != "" {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid recovery action"))
		}
		res, err := s.kernel.RestoreRetention(ctx, auth.PrincipalFrom(ctx), req)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		out := api.RestoreSummary{Dependencies: referenceGraphDTO(res.Dependencies), MetadataBytesDelta: res.MetadataBytesDelta, MetadataFiles: res.MetadataFiles, RecoverUntil: res.RecoverUntil, RestoredAt: res.RestoredAt, Files: res.Files, Bytes: res.Bytes, UsedBytes: res.UsedBytes, QuotaBytes: res.QuotaBytes, Conflicts: res.Conflicts, FirstConflict: res.FirstConflict}
		for _, c := range res.ConflictItems {
			out.ConflictItems = append(out.ConflictItems, api.RecoveryConflict(c))
		}
		if !res.Token.IsZero() && res.RestoredAt == nil {
			out.Token = res.Token.String()
			out.ExpiresAt = &res.ExpiresAt
		}
		if res.RestoredAt != nil {
			s.recordPrincipalAudit(ctx, "retention.restore", "repository", in.ID, "success", struct {
				PlanID string `json:"planId"`
				Files  int64  `json:"files"`
				Bytes  int64  `json:"bytes"`
			}{in.PlanID, res.Files, res.Bytes})
		}
		return &struct{ Body api.RestoreSummary }{out}, nil
	})
}
