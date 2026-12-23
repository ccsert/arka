package httpapi

import (
	"context"
	"net/http"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

func (s *Server) registerRetentionProtection() {
	const path = "/api/v1/repositories/{id}/retention"
	s.registerRetentionHolds(path + "/holds")
	huma.Register(s.humaAPI, huma.Operation{OperationID: "setRetentionProtection", Method: http.MethodPut, Path: path + "/protection", Summary: "Protect build outputs and a release directory while automatic cleanup is paused", Tags: []string{"Retention"}}, func(ctx context.Context, in *struct {
		ID   string `path:"id" format:"uuid"`
		Body api.SetRetentionProtectionRequest
	}) (*struct{ Body api.RetentionPolicy }, error) {
		_, repo, err := s.retentionOperations(ctx, in.ID)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		if s.retention == nil {
			return nil, toAPIError(ctx, domain.InvalidState("retention unavailable"))
		}
		guard := domain.RetentionProtection{BuildProtection: in.Body.BuildProtection, ProtectedPrefix: in.Body.ProtectedPrefix}
		if err := s.retention.SetProtection(ctx, auth.PrincipalFrom(ctx), repo, in.Body.ExpectedUpdatedAt, guard); err != nil {
			return nil, toAPIError(ctx, err)
		}
		s.recordPrincipalAudit(ctx, "retention.protection", "repository", in.ID, "success", in.Body)
		pol, err := s.enterprise.GetRetentionPolicyByRepo(ctx, repo)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		return s.retentionPolicyOutput(ctx, pol)
	})
	huma.Register(s.humaAPI, huma.Operation{OperationID: "explainRetention", Method: http.MethodGet, Path: path + "/explain", Summary: "Explain a single file under the current saved retention policy without authorizing deletion", Tags: []string{"Retention"}}, func(ctx context.Context, in *api.AssetDetailInput) (*struct{ Body api.RetentionExplanation }, error) {
		_, id, err := s.retentionOperations(ctx, in.ID)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		if s.retention == nil {
			return nil, toAPIError(ctx, domain.InvalidState("retention unavailable"))
		}
		v, err := s.retention.Explain(ctx, auth.PrincipalFrom(ctx), id, in.Path)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		var conditions []api.RetentionCondition
		for _, outcome := range v.Conditions {
			conditions = append(conditions, api.RetentionCondition{Policy: outcome.Policy, Outcome: outcome.Outcome, Group: outcome.Group})
		}
		return &struct{ Body api.RetentionExplanation }{api.RetentionExplanation{Held: v.Held, GuardPath: v.GuardPath, Conditions: conditions, Path: v.Path, Reason: v.Reason, Build: v.Build, ProtectedPrefix: v.ProtectedPrefix, PolicyUpdatedAt: v.PolicyUpdatedAt, EvaluatedAt: v.EvaluatedAt, Matches: v.Matches, ProtectedBy: v.ProtectedBy, KeptBy: v.KeptBy, Groups: v.Groups}}, nil
	})
}
