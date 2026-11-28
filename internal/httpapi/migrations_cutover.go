package httpapi

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

type reconciliationQuery struct {
	ID         string `path:"id" format:"uuid"`
	Kind       string `query:"kind" enum:"asset,user,role,privilege,content_selector,routing_rule,repository_config"`
	Status     string `query:"status" enum:"succeeded,failed,manual_required,blocked,skipped"`
	Repository string `query:"repository"`
	Limit      int    `query:"limit" minimum:"1" maximum:"200" default:"50"`
	Offset     int    `query:"offset" minimum:"0"`
}
type cutoverReadinessQuery struct {
	ID         string `path:"id" format:"uuid"`
	SourceWide bool   `query:"sourceWide" doc:"Aggregate enrolled cutover repositories for the same Nexus source"`
	Limit      int    `query:"limit" minimum:"1" maximum:"200" default:"50" doc:"Maximum stored blocker rows per repository"`
	Offset     int    `query:"offset" minimum:"0" doc:"Stored blocker offset per repository"`
}

func cutoverJobID(raw string) (domain.MigrationJobID, error) {
	id, err := domain.ParseMigrationJobID(raw)
	if err != nil {
		return id, domain.InvalidInput("invalid migration job id")
	}
	return id, nil
}

func (s *Server) registerMigrationCutoverRoutes() {
	const base = "/api/v1/migrations/jobs/{id}"
	tags := []string{"Migrations"}
	huma.Register(s.humaAPI, huma.Operation{OperationID: "getMigrationReconciliation", Method: http.MethodGet,
		Path: base + "/reconciliation", Summary: "List persisted migration reconciliation items", Tags: tags},
		func(ctx context.Context, in *reconciliationQuery) (*struct {
			Body api.MigrationReconciliationResponse
		}, error) {
			id, err := cutoverJobID(in.ID)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			state, err := s.kernel.MigrationCutoverReport(ctx, auth.PrincipalFrom(ctx), id, spi.MigrationItemFilter{
				Kind: spi.MigrationItemKind(in.Kind), Status: spi.MigrationItemStatus(in.Status), Repository: in.Repository, Limit: in.Limit, Offset: in.Offset,
			})
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			return &struct {
				Body api.MigrationReconciliationResponse
			}{mapReconciliation(state)}, nil
		})
	huma.Register(s.humaAPI, huma.Operation{OperationID: "getMigrationCutoverReadiness", Method: http.MethodGet,
		Path: base + "/cutover-readiness", Summary: "Check whether enrolled Nexus repositories are ready for cutover", Tags: tags},
		func(ctx context.Context, in *cutoverReadinessQuery) (*struct {
			Body api.MigrationCutoverReadinessResponse
		}, error) {
			id, err := cutoverJobID(in.ID)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			states, err := s.kernel.MigrationCutoverReadiness(ctx, auth.PrincipalFrom(ctx), id, in.SourceWide, in.Limit, in.Offset)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			return &struct {
				Body api.MigrationCutoverReadinessResponse
			}{mapReadiness(states)}, nil
		})
	huma.Register(s.humaAPI, huma.Operation{OperationID: "syncMigrationCutover", Method: http.MethodPost,
		Path: base + "/sync", Summary: "Queue an incremental Nexus migration pass from the saved watermark", Tags: tags, DefaultStatus: http.StatusAccepted},
		func(ctx context.Context, in *struct {
			ID   string `path:"id" format:"uuid"`
			Body api.MigrationSyncRequest
		}) (*struct{ Body api.MigrationJob }, error) {
			return s.enqueueCutoverPass(ctx, in.ID, spi.MigrationCutoverOptions{Mode: "sync", Since: in.Body.Since})
		})
	huma.Register(s.humaAPI, huma.Operation{OperationID: "retryFailedMigrationItems", Method: http.MethodPost,
		Path: base + "/retry-failed", Summary: "Queue a retry of selected failed migration items", Tags: tags, DefaultStatus: http.StatusAccepted},
		func(ctx context.Context, in *struct {
			ID   string `path:"id" format:"uuid"`
			Body api.RetryFailedMigrationRequest
		}) (*struct{ Body api.MigrationJob }, error) {
			return s.enqueueCutoverPass(ctx, in.ID, spi.MigrationCutoverOptions{Mode: "retry", Filter: spi.MigrationItemFilter{
				Kind: spi.MigrationItemKind(in.Body.Kind), Repository: in.Body.Repository, Keys: in.Body.ItemIDs,
			}})
		})
}

func (s *Server) enqueueCutoverPass(ctx context.Context, rawID string, opts spi.MigrationCutoverOptions) (*struct{ Body api.MigrationJob }, error) {
	id, err := cutoverJobID(rawID)
	if err != nil {
		return nil, toAPIError(ctx, err)
	}
	job, err := s.kernel.QueueMigrationCutoverPass(ctx, auth.PrincipalFrom(ctx), id, opts)
	if err != nil {
		return nil, toAPIError(ctx, err)
	}
	return &struct{ Body api.MigrationJob }{mapMigrationJob(job)}, nil
}

func mapReconciliation(state spi.MigrationCutoverState) api.MigrationReconciliationResponse {
	out := api.MigrationReconciliationResponse{
		JobID: state.Job.ID.String(), JobStatus: string(state.Job.Status), SourceRepository: state.Job.SourceRepoName,
		TargetRepositoryID: state.Job.TargetRepoID.String(), TargetRepository: state.TargetName, Watermark: state.Watermark,
		VerifiedAt: state.VerifiedAt, Total: state.Total, Items: make([]api.MigrationReconciliationItem, 0, len(state.Items)),
		Counts: make([]api.MigrationEntityCount, 0, len(state.Counts)),
	}
	for _, item := range state.Items {
		out.Items = append(out.Items, api.MigrationReconciliationItem{
			Kind: string(item.Kind), ItemID: item.Key, Status: string(item.Status), Reason: item.Reason, Expression: item.Expression,
			RetryCount: item.RetryCount, LastAttemptAt: item.LastAttemptAt, SourceModifiedAt: item.SourceModifiedAt,
		})
	}
	for _, count := range state.Counts {
		out.Counts = append(out.Counts, api.MigrationEntityCount{Kind: string(count.Kind), Status: string(count.Status), Total: count.Count})
		if count.Status == spi.MigrationFailed {
			out.FailedTotal += count.Count
		}
	}
	return out
}

func mapReadiness(states []spi.MigrationCutoverState) api.MigrationCutoverReadinessResponse {
	out := api.MigrationCutoverReadinessResponse{Items: make([]api.MigrationRepositoryReadiness, 0, len(states)), Total: len(states)}
	type countKey struct {
		kind   spi.MigrationItemKind
		status spi.MigrationItemStatus
	}
	counts := make(map[countKey]int64)
	allScanned := true
	for _, state := range states {
		repo := mapRepositoryReadiness(state)
		out.Items = append(out.Items, repo)
		switch repo.Status {
		case "verified":
			out.Verified++
		case "manual_required":
			out.ManualRequired++
		default:
			out.Blocked++
		}
		for _, count := range state.Counts {
			counts[countKey{count.Kind, count.Status}] += count.Count
			if count.Status == spi.MigrationFailed {
				out.FailedTotal += count.Count
			}
		}
		allScanned = allScanned && repo.Watermark != nil
		if repo.Watermark != nil && (out.Watermark == nil || repo.Watermark.Before(*out.Watermark)) {
			out.Watermark = repo.Watermark
		}
	}
	if !allScanned {
		out.Watermark = nil
	}
	out.Counts = make([]api.MigrationEntityCount, 0, len(counts))
	for key, count := range counts {
		out.Counts = append(out.Counts, api.MigrationEntityCount{Kind: string(key.kind), Status: string(key.status), Total: count})
	}
	slices.SortFunc(out.Counts, func(a, b api.MigrationEntityCount) int {
		if a.Kind != b.Kind {
			return strings.Compare(a.Kind, b.Kind)
		}
		return strings.Compare(a.Status, b.Status)
	})
	return out
}

func mapRepositoryReadiness(state spi.MigrationCutoverState) api.MigrationRepositoryReadiness {
	repo := api.MigrationRepositoryReadiness{Status: "verified", JobID: state.Job.ID.String(), SourceRepository: state.Job.SourceRepoName,
		TargetRepositoryID: state.Job.TargetRepoID.String(), TargetRepository: state.TargetName, Watermark: state.Watermark,
		VerifiedAt: state.VerifiedAt, Blockers: make([]api.MigrationCutoverBlocker, 0, len(state.Items)+1), BlockerTotal: state.Total}
	var manual, blocked bool
	for _, count := range state.Counts {
		manual = manual || count.Status == spi.MigrationManual
		blocked = blocked || count.Status == spi.MigrationBlocked || count.Status == spi.MigrationFailed
	}
	for _, item := range state.Items {
		action := "Resolve the source and target discrepancy and synchronize again."
		switch item.Status {
		case spi.MigrationFailed:
			action = "Resolve the failure and retry this item."
		case spi.MigrationManual:
			action = "Review the source configuration, establish an equivalent policy and synchronize again."
		}
		repo.Blockers = append(repo.Blockers, api.MigrationCutoverBlocker{Kind: string(item.Kind), ItemID: item.Key, Status: string(item.Status),
			Reason: item.Reason, Expression: item.Expression, SuggestedAction: action})
	}
	switch {
	case state.Mode != "" && (state.Job.Status == domain.MigrationStatusPending || state.Job.Status == domain.MigrationStatusRunning):
		addReadinessBlocker(&repo, "in_progress", "Migration pass is in progress.", "Wait for the pass to complete.")
		blocked = true
	case state.Drifted:
		addReadinessBlocker(&repo, "target_drift", "Target state changed after the verification pass.", "Synchronize and reverify before cutover.")
		blocked = true
	case state.Job.Status != domain.MigrationStatusCompleted:
		reason := state.Job.LastError
		if reason == "" {
			reason = "Migration has no completed verification pass."
		}
		addReadinessBlocker(&repo, "pass_incomplete", reason, "Resolve the migration error and synchronize again.")
		blocked = true
	case state.VerifiedAt == nil && !blocked && !manual:
		addReadinessBlocker(&repo, "verification_missing", "Migration has no verified target inventory.", "Synchronize before cutover.")
		blocked = true
	}
	if blocked {
		repo.Status = "blocked"
	} else if manual {
		repo.Status = "manual_required"
	}
	return repo
}
func addReadinessBlocker(repo *api.MigrationRepositoryReadiness, key, reason, action string) {
	repo.Blockers = append(repo.Blockers, api.MigrationCutoverBlocker{Kind: string(spi.MigrationRepository), ItemID: key, Status: "blocked", Reason: reason, SuggestedAction: action})
	repo.BlockerTotal++
}
