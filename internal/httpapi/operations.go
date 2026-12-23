package httpapi

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

type jobPath struct {
	ID string `path:"id" format:"uuid"`
}

type jobOutput struct{ Body api.AsyncJob }

func (s *Server) requireOperations(ctx context.Context) error {
	if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
		return err
	}
	if s.operations == nil {
		return domain.StorageError("operations store unavailable", nil)
	}
	return nil
}

func (s *Server) registerOperationsRoutes() {
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "getReadiness", Method: http.MethodGet, Path: "/api/v1/ready",
		Summary: "Check PostgreSQL and default blob storage readiness", Tags: []string{"System"},
		Errors: []int{http.StatusServiceUnavailable},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body api.ReadinessResponse }, error) {
		if s.kernel == nil {
			return nil, toAPIError(ctx, domain.StorageError("readiness checks unavailable", nil))
		}
		r := s.kernel.CheckReadiness(ctx, s.replicaID)
		checks := make([]api.ReadinessCheck, 0, len(r.Checks))
		for _, check := range r.Checks {
			checks = append(checks, api.ReadinessCheck(check))
		}
		body := api.ReadinessResponse{Status: r.Status, Version: s.version, ReplicaID: r.ReplicaID, Checks: checks}
		if r.Status != "ready" {
			problem := toAPIError(ctx, domain.StorageError("readiness checks failed", nil)).(*problemDetail)
			problem.Readiness = &body
			return nil, problem
		}
		return &struct{ Body api.ReadinessResponse }{Body: body}, nil
	})

	const path = "/api/v1/jobs"
	op := func(id, method, suffix, summary string, status int) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: path + suffix,
			Tags: []string{"Operations"}, Summary: summary, DefaultStatus: status}
	}
	huma.Register(s.humaAPI, op("listJobs", http.MethodGet, "", "List durable jobs", http.StatusOK),
		func(ctx context.Context, input *struct {
			Kind      string `query:"kind" enum:",blob_gc,retention_run,retention_impact,metadata_reindex,webhook_delivery,migration_sync,vulnerability_scan"`
			Status    string `query:"status" enum:",queued,running,succeeded,failed,dead_letter,canceled"`
			Attention string `query:"attention" enum:",open,acknowledged" doc:"Filter terminal failed jobs by acknowledgement state"`
			RepoID    string `query:"repoId" format:"uuid"`
			Limit     int    `query:"limit" default:"50" minimum:"1" maximum:"200"`
			Offset    int    `query:"offset" default:"0" minimum:"0"`
		}) (*struct{ Body api.AsyncJobList }, error) {
			if err := s.requireOperations(ctx); err != nil {
				return nil, toAPIError(ctx, err)
			}
			repo, err := parseOptionalJobRepo(input.RepoID)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			jobs, total, err := s.operations.ListAsyncJobs(ctx, domain.AsyncJobFilter{
				Kind: domain.AsyncJobKind(input.Kind), Status: domain.AsyncJobStatus(input.Status), RepoID: repo,
				Limit: input.Limit, Offset: input.Offset, Attention: input.Attention,
			})
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			items := make([]api.AsyncJob, 0, len(jobs))
			for _, job := range jobs {
				items = append(items, mapJob(job))
			}
			return &struct{ Body api.AsyncJobList }{Body: api.AsyncJobList{Items: items, Total: total}}, nil
		})
	s.registerJobAcknowledgementRoutes()
	s.registerRetentionJobPreview()
	huma.Register(s.humaAPI, op("enqueueJob", http.MethodPost, "", "Enqueue a maintenance job", http.StatusAccepted),
		func(ctx context.Context, input *struct{ Body api.EnqueueJobRequest }) (*jobOutput, error) {
			if err := s.requireOperations(ctx); err != nil {
				return nil, toAPIError(ctx, err)
			}
			b := input.Body
			repo, err := parseOptionalJobRepo(b.RepoID)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			kind := domain.AsyncJobKind(b.Kind)
			switch kind {
			case domain.JobKindRetentionRun, domain.JobKindMetadataReindex:
				if repo == nil {
					return nil, toAPIError(ctx, domain.InvalidInput("repoId is required"))
				}
				if _, err := s.kernel.Store().GetRepository(ctx, *repo); err != nil {
					return nil, toAPIError(ctx, err)
				}
			case domain.JobKindBlobGC:
				if repo != nil {
					return nil, toAPIError(ctx, domain.InvalidInput("blob GC is cluster-wide"))
				}
			default:
				return nil, toAPIError(ctx, domain.InvalidInput("job kind cannot be queued manually"))
			}
			if kind == domain.JobKindRetentionRun && !b.DryRun {
				s.recordUnconfirmedRetention(ctx, *repo, "enqueue")
				return nil, toAPIError(ctx, domain.Conflict("manual retention jobs are preview-only; execute a confirmed plan from the repository"))
			}
			if kind == domain.JobKindMetadataReindex && b.DryRun {
				return nil, toAPIError(ctx, domain.InvalidInput("metadata reindex does not support dry run"))
			}
			if kind != domain.JobKindBlobGC && b.Limit != 0 {
				return nil, toAPIError(ctx, domain.InvalidInput("limit is only supported by blob GC"))
			}
			if b.ExpectedUpdatedAt != nil && kind != domain.JobKindRetentionRun {
				return nil, toAPIError(ctx, domain.InvalidInput("expectedUpdatedAt requires a retention preview"))
			}
			if kind == domain.JobKindRetentionRun && s.enterprise != nil {
				policy, err := s.enterprise.GetRetentionPolicyByRepo(ctx, *repo)
				if err == nil {
					if b.ExpectedUpdatedAt != nil && !policy.UpdatedAt.Equal(*b.ExpectedUpdatedAt) {
						return nil, toAPIError(ctx, domain.Conflict("policy changed; reload before previewing"))
					}
					b.ExpectedUpdatedAt = &policy.UpdatedAt
				} else if b.ExpectedUpdatedAt != nil || !domain.IsCode(err, domain.ErrCodeNotFound) {
					return nil, toAPIError(ctx, err)
				}
			}
			raw, _ := json.Marshal(spi.MaintenanceJobPayload{PreviewPolicyVersion: b.ExpectedUpdatedAt, DryRun: b.DryRun, Limit: b.Limit})
			job, err := s.operations.EnqueueAsyncJob(ctx, domain.AsyncJob{Kind: kind, RepoID: repo, Payload: raw,
				CreatedBy: auth.PrincipalFrom(ctx).Username, MaxAttempts: b.MaxAttempts})
			return asyncJobOutput(ctx, job, err)
		})
	huma.Register(s.humaAPI, op("getJob", http.MethodGet, "/{id}", "Get a durable job", http.StatusOK),
		s.jobAction(spi.OperationsStore.GetAsyncJob))
	huma.Register(s.humaAPI, op("retryJob", http.MethodPost, "/{id}/retry", "Retry a terminal job", http.StatusOK),
		s.jobAction(spi.OperationsStore.RetryAsyncJob))
	huma.Register(s.humaAPI, op("cancelJob", http.MethodPost, "/{id}/cancel", "Cancel a queued or running job", http.StatusOK),
		s.jobAction(spi.OperationsStore.CancelAsyncJob))
}

func (s *Server) jobAction(action func(spi.OperationsStore, context.Context, domain.AsyncJobID) (domain.AsyncJob, error)) func(context.Context, *jobPath) (*jobOutput, error) {
	return func(ctx context.Context, input *jobPath) (*jobOutput, error) {
		if err := s.requireOperations(ctx); err != nil {
			return nil, toAPIError(ctx, err)
		}
		id, err := domain.ParseAsyncJobID(input.ID)
		if err != nil || id.IsZero() {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid job ID"))
		}
		job, err := action(s.operations, ctx, id)
		return asyncJobOutput(ctx, job, err)
	}
}

func parseOptionalJobRepo(raw string) (*domain.RepoID, error) {
	if raw == "" {
		return nil, nil
	}
	id, err := domain.ParseRepoID(raw)
	if err != nil || id.IsZero() {
		return nil, domain.InvalidInput("invalid repoId")
	}
	return &id, nil
}

func asyncJobOutput(ctx context.Context, j domain.AsyncJob, err error) (*jobOutput, error) {
	if err != nil {
		return nil, toAPIError(ctx, err)
	}
	return &jobOutput{Body: mapJob(j)}, nil
}

func mapJob(j domain.AsyncJob) api.AsyncJob {
	job := api.AsyncJob{RetentionPreview: retentionJobPreview(j), ID: j.ID.String(), Kind: string(j.Kind), Status: string(j.Status),
		Payload: j.Payload, Result: j.Result, Attempts: j.Attempts, MaxAttempts: j.MaxAttempts,
		AcknowledgedAt: j.AcknowledgedAt, AcknowledgedBy: j.AcknowledgedBy, AcknowledgementReason: j.AcknowledgementReason,
		RunAfter: j.RunAfter, LockedBy: j.LockedBy, LockedAt: j.LockedAt, LeaseUntil: j.LeaseUntil,
		LastError: j.LastError, CreatedBy: j.CreatedBy, StartedAt: j.StartedAt, CompletedAt: j.CompletedAt,
		CreatedAt: j.CreatedAt, UpdatedAt: j.UpdatedAt}
	if j.Kind == domain.JobKindRetentionImpact {
		job.BindingImpact = mapImpactJob(j)
		job.Payload, job.Result = nil, nil
	}
	if j.RepoID != nil {
		job.RepoID = j.RepoID.String()
	}
	return job
}
