package httpapi

import (
	"context"
	"net/http"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

func (s *Server) registerJobAcknowledgementRoutes() {
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "getJobSummary", Method: http.MethodGet, Path: "/api/v1/jobs/summary",
		Summary: "Count durable jobs and separate open failures from acknowledged ones", Tags: []string{"Operations"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body api.AsyncJobSummary }, error) {
		if err := s.requireOperations(ctx); err != nil {
			return nil, toAPIError(ctx, err)
		}
		summary, err := s.operations.JobSummary(ctx)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		return &struct{ Body api.AsyncJobSummary }{Body: api.AsyncJobSummary(summary)}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "setJobAcknowledgement", Method: http.MethodPut, Path: "/api/v1/jobs/{id}/acknowledgement",
		Summary: "Acknowledge or reopen a failed job alert, preserving its original failed status and error", Tags: []string{"Operations"},
	}, func(ctx context.Context, in *struct {
		ID   string `path:"id" format:"uuid"`
		Body api.JobAcknowledgementRequest
	}) (*jobOutput, error) {
		if err := s.requireOperations(ctx); err != nil {
			return nil, toAPIError(ctx, err)
		}
		id, err := domain.ParseAsyncJobID(in.ID)
		if err != nil || id.IsZero() {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid job ID"))
		}
		b := in.Body
		reason := strings.TrimSpace(b.Reason)
		if (b.Acknowledged && reason == "") || b.ExpectedUpdatedAt.IsZero() {
			return nil, toAPIError(ctx, domain.InvalidInput("observed updatedAt and a reason for acknowledgement are required"))
		}
		j, err := s.operations.SetJobAcknowledgement(ctx, id, auth.PrincipalFrom(ctx).Username, reason, b.Acknowledged, b.ExpectedUpdatedAt)
		if err == nil {
			s.recordPrincipalAudit(ctx, "job.acknowledgement.update", "job", id.String(), "success", struct {
				Acknowledged bool   `json:"acknowledged"`
				Reason       string `json:"reason,omitempty"`
			}{b.Acknowledged, j.AcknowledgementReason})
		}
		return asyncJobOutput(ctx, j, err)
	})
}
