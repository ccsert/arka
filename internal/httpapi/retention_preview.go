package httpapi

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

func retentionJobPreview(job domain.AsyncJob) *api.RetentionPreview {
	if job.Kind != domain.JobKindRetentionRun || job.RepoID == nil ||
		(job.Status != domain.JobStatusRunning && job.Status != domain.JobStatusSucceeded) {
		return nil
	}
	var p spi.RetentionPreviewProgress
	if json.Unmarshal(job.Result, &p) != nil || !p.DryRun || p.Stage == "" || p.RepoID != *job.RepoID {
		return nil
	}
	out := &api.RetentionPreview{GuardedFiles: p.GuardedFiles, Stage: p.Stage, Scanned: p.Scanned, EvaluatedCount: p.EvaluatedCount,
		CandidateCount: p.DeletedAssets, LogicalBytes: p.ReclaimedBytes, CompanionCount: p.CompanionCount,
		PolicyUpdatedAt: p.PolicyUpdatedAt, EvaluatedAt: p.EvaluatedAt, Versions: p.Versions}
	if job.Status == domain.JobStatusSucceeded && job.CompletedAt != nil {
		end := job.CompletedAt.Add(spi.PreviewLifetime)
		out.ExpiresAt = &end
	}
	return out
}

func (s *Server) registerRetentionJobPreview() {
	huma.Register(s.humaAPI, huma.Operation{OperationID: "listRetentionPreviewItems", Method: http.MethodGet,
		Path: "/api/v1/jobs/{id}/retention-preview", Summary: "Page through a completed read-only retention preview for seven days (admin only)", Tags: []string{"Operations"}},
		func(ctx context.Context, in *struct {
			ID     string `path:"id" format:"uuid"`
			Limit  int    `query:"limit" default:"50" minimum:"1" maximum:"500"`
			Offset int    `query:"offset" default:"0" minimum:"0"`
		}) (*struct{ Body api.RetentionPreviewPage }, error) {
			if err := s.requireOperations(ctx); err != nil {
				return nil, toAPIError(ctx, err)
			}
			id, err := domain.ParseAsyncJobID(in.ID)
			if err != nil || id.IsZero() {
				return nil, toAPIError(ctx, domain.InvalidInput("invalid preview job id"))
			}
			store, ok := s.operations.(spi.RetentionPreviewStore)
			if !ok {
				return nil, toAPIError(ctx, domain.InvalidState("preview details unavailable"))
			}
			rows, total, err := store.PreviewItems(ctx, id, in.Limit, in.Offset)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			items := make([]api.RetentionPreviewItem, 0, len(rows))
			for _, row := range rows {
				c := row.Candidate
				items = append(items, api.RetentionPreviewItem{Path: c.Path, SizeBytes: row.SizeBytes, Policies: c.Policies, RuleGroups: c.RuleGroups, Derived: c.Derived})
			}
			return &struct{ Body api.RetentionPreviewPage }{api.RetentionPreviewPage{Items: items, Total: total}}, nil
		})
}
