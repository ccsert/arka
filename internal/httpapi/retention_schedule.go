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

func scheduleDTO(schedule *domain.RetentionSchedule) *api.RetentionSchedule {
	if schedule == nil {
		return nil
	}
	v := api.RetentionSchedule(*schedule)
	return &v
}

func (s *Server) retentionOperations(ctx context.Context, id string) (spi.RetentionOperations, domain.RepoID, error) {
	var repo domain.RepoID
	if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
		return nil, repo, err
	}
	repo, err := domain.ParseRepoID(id)
	if err != nil || repo.IsZero() {
		return nil, repo, domain.InvalidInput("invalid repository id")
	}
	store, ok := s.enterprise.(spi.RetentionOperations)
	if !ok {
		return nil, repo, domain.InvalidState("retention operations unavailable")
	}
	return store, repo, nil
}

type RetentionHistoryInput struct {
	ID     string `path:"id" format:"uuid"`
	Limit  int    `query:"limit" minimum:"1" maximum:"100" default:"20"`
	Offset int    `query:"offset" minimum:"0" default:"0"`
}

func (s *Server) registerRetentionOperations() {
	const path = "/api/v1/repositories/{id}/retention"
	huma.Register(s.humaAPI, huma.Operation{OperationID: "setRetentionSchedule", Method: http.MethodPut, Path: path + "/schedule", Summary: "Set the combined daily window and deletion ceilings or pause shared automation (admin only)", Tags: []string{"Retention"}}, func(ctx context.Context, in *struct {
		ID   string `path:"id" format:"uuid"`
		Body api.SetRetentionScheduleRequest
	}) (*struct{ Body api.RetentionPolicy }, error) {
		store, repo, err := s.retentionOperations(ctx, in.ID)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		b := in.Body
		c := domain.RetentionScheduleChange{RepoID: repo, ActorID: auth.PrincipalFrom(ctx).UserID, Expected: b.ExpectedUpdatedAt}
		switch b.Mode {
		case "daily":
			if s.retentionInterval <= 0 {
				return nil, toAPIError(ctx, domain.Conflict("retention scheduler is disabled"))
			}
			c.PlanID, err = domain.ParseRetentionPlanID(b.PlanID)
			if err != nil || c.PlanID.IsZero() || b.Schedule == nil {
				return nil, toAPIError(ctx, domain.InvalidInput("a preview and daily limits are required"))
			}
			schedule := domain.RetentionSchedule(*b.Schedule)
			if _, err := schedule.Location(); err != nil {
				return nil, toAPIError(ctx, err)
			}
			c.Schedule = &schedule
		case "manual":
			if b.PlanID != "" || b.Schedule != nil {
				return nil, toAPIError(ctx, domain.InvalidInput("manual mode does not accept a schedule or plan"))
			}
		default:
			return nil, toAPIError(ctx, domain.InvalidInput("invalid schedule mode"))
		}
		if err := store.SetRetentionSchedule(ctx, c); err != nil {
			return nil, toAPIError(ctx, err)
		}
		s.recordPrincipalAudit(ctx, "retention.schedule", "repository", in.ID, "success", b)
		pol, err := s.enterprise.GetRetentionPolicyByRepo(ctx, repo)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		return s.retentionPolicyOutput(ctx, pol)
	})
	huma.Register(s.humaAPI, huma.Operation{OperationID: "listRetentionHistory", Method: http.MethodGet, Path: path + "/history", Summary: "List retention plans and protected manual deletions from the last 30 days (admin only)", Tags: []string{"Retention"}}, func(ctx context.Context, in *struct {
		RetentionHistoryInput
		RecoverableOnly bool `query:"recoverableOnly" doc:"Only unexpired batches that have not been restored"`
	}) (*struct{ Body api.RetentionHistoryList }, error) {
		store, repo, err := s.retentionOperations(ctx, in.ID)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		rows, total, err := store.RetentionHistory(ctx, repo, in.Limit, in.Offset, in.RecoverableOnly)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		items := make([]api.RetentionHistoryEntry, 0, len(rows))
		for _, r := range rows {
			item := api.RetentionHistoryEntry{
				NamedReferences: r.NamedReferences, ManualTarget: r.ManualTarget, RecoverUntil: r.RecoverUntil, RestoredAt: r.RestoredAt, Versions: r.Versions,
				PlanID: r.ID.String(), Scheduled: r.ActorID.IsZero(), RecordedAt: r.RecordedAt,
				PolicyUpdatedAt: r.PolicyUpdatedAt, BlockedBy: r.BlockedBy, Files: r.Files,
				LogicalBytes: r.Bytes, RepositoryFiles: r.RepositoryFiles, Limits: scheduleDTO(r.Limit),
			}
			if r.Inventory != nil {
				inventory := api.RetentionInventory(*r.Inventory)
				item.Inventory = &inventory
			}
			if !item.Scheduled {
				item.ActorID = r.ActorID.String()
			}
			items = append(items, item)
		}
		return &struct{ Body api.RetentionHistoryList }{api.RetentionHistoryList{Items: items, Total: total}}, nil
	})
	huma.Register(s.humaAPI, huma.Operation{OperationID: "listRetentionHistoryItems", Method: http.MethodGet, Path: path + "/history/{planId}/items", Summary: "List recorded candidate paths and selection reasons for a retention plan (admin only)", Tags: []string{"Retention"}}, func(ctx context.Context, in *struct {
		RetentionHistoryInput
		PlanID string `path:"planId" format:"uuid"`
	}) (*struct{ Body api.RetentionHistoryItemList }, error) {
		store, repo, err := s.retentionOperations(ctx, in.ID)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		plan, err := domain.ParseRetentionPlanID(in.PlanID)
		if err != nil || plan.IsZero() {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid plan id"))
		}
		rows, total, err := store.RetentionHistoryItems(ctx, repo, plan, in.Limit, in.Offset)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		items := make([]api.RetentionCandidate, 0, len(rows))
		for _, r := range rows {
			items = append(items, api.RetentionCandidate(r))
		}
		return &struct{ Body api.RetentionHistoryItemList }{api.RetentionHistoryItemList{Items: items, Total: total}}, nil
	})
}

func (s *Server) registerRetentionOverview(path string) {
	huma.Register(s.humaAPI, huma.Operation{OperationID: "getRetentionOverview", Method: http.MethodGet, Path: path + "/overview", Summary: "Summarize cleanup receipts and subsequent restores across repositories (admin only)", Tags: []string{"Retention"}}, func(ctx context.Context, in *struct {
		Days   int `query:"days" minimum:"1" maximum:"30" default:"7"`
		Limit  int `query:"limit" minimum:"1" maximum:"100" default:"20"`
		Offset int `query:"offset" minimum:"0" default:"0"`
	}) (*struct{ Body api.RetentionOverview }, error) {
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		store, ok := s.enterprise.(spi.RetentionOperations)
		if !ok {
			return nil, toAPIError(ctx, domain.InvalidState("retention history unavailable"))
		}
		page, err := store.RetentionOverview(ctx, in.Days, in.Limit, in.Offset)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		body := api.RetentionOverview{Total: page.Total, Totals: api.RetentionTotals(page.Totals), Items: make([]api.RepositoryRetentionTotals, 0, len(page.Items))}
		for _, row := range page.Items {
			body.Items = append(body.Items, api.RepositoryRetentionTotals{RepoID: row.RepoID.String(), Name: row.Name, Totals: api.RetentionTotals(row.Totals)})
		}
		return &struct{ Body api.RetentionOverview }{body}, nil
	})
}
