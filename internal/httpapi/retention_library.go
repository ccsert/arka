package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"unicode"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

func definitionDTO(d domain.RetentionDefinition) api.RetentionDefinition {
	ids := make([]string, 0, len(d.Repositories))
	for _, id := range d.Repositories {
		ids = append(ids, id.String())
	}
	return api.RetentionDefinition{Archived: d.Archived, StateRevision: d.StateRevision, ID: d.ID.String(), Name: d.Name, Version: d.Version, PathPrefix: d.PathPrefix, ProtectOnly: d.ProtectOnly, MaxAgeDays: d.MaxAgeDays, KeepLatest: d.KeepLatest, RepoIDs: ids, CreatedAt: d.CreatedAt}
}

func (s *Server) retentionLibrary(ctx context.Context) (spi.RetentionLibrary, error) {
	if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
		return nil, err
	}
	lib, ok := s.enterprise.(spi.RetentionLibrary)
	if !ok {
		return nil, domain.InvalidState("retention library unavailable")
	}
	return lib, nil
}

func (s *Server) registerRetentionLibrary() {
	const path = "/api/v1/retention-policies"
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "listRetentionDefinitions", Method: http.MethodGet, Path: path, Summary: "List published retention policy versions and pinned repositories (admin only)", Tags: []string{"Retention"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body api.RetentionDefinitionList }, error) {
		lib, err := s.retentionLibrary(ctx)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		defs, err := lib.ListRetentionDefinitions(ctx)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		items := make([]api.RetentionDefinition, 0, len(defs))
		for _, d := range defs {
			items = append(items, definitionDTO(d))
		}
		return &struct{ Body api.RetentionDefinitionList }{api.RetentionDefinitionList{Items: items, Total: len(items)}}, nil
	})
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "publishRetentionDefinition", Method: http.MethodPost, Path: path, Summary: "Publish an immutable retention policy version without changing bindings (admin only)", Tags: []string{"Retention"}, DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *struct {
		Body api.PublishRetentionDefinitionRequest
	}) (*struct{ Body api.RetentionDefinition }, error) {
		lib, err := s.retentionLibrary(ctx)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		b := in.Body
		name := strings.TrimSpace(b.Name)
		prefix := b.PathPrefix
		if name == "" || strings.IndexFunc(name, unicode.IsControl) >= 0 || b.AllPaths != (prefix == "") || strings.TrimSpace(prefix) != prefix {
			return nil, toAPIError(ctx, domain.InvalidInput("provide a policy name and either one directory or an explicit whole-repository scope"))
		}
		if prefix != "" {
			if !strings.HasSuffix(prefix, "/") {
				prefix += "/"
			}
			if !auth.ValidResourcePath(prefix) || strings.HasPrefix(prefix, "/") || strings.Contains(prefix, "//") || len(prefix) > 1024 {
				return nil, toAPIError(ctx, domain.InvalidInput("invalid retention directory"))
			}
		}
		if b.ProtectOnly != (b.KeepLatest == 0 && b.MaxAgeDays == 0) {
			return nil, toAPIError(ctx, domain.InvalidInput("cleanup requires age or a keep count; protection cannot have cleanup conditions"))
		}
		d, err := lib.PublishRetentionDefinition(ctx, domain.RetentionDefinition{ID: domain.NewRetentionDefinitionID(), Name: name, Version: b.PreviousVersion + 1, PathPrefix: prefix, ProtectOnly: b.ProtectOnly, KeepLatest: b.KeepLatest, MaxAgeDays: b.MaxAgeDays})
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		s.recordPrincipalAudit(ctx, "retention.publish", "retention_definition", d.ID.String(), "success", b)
		return &struct{ Body api.RetentionDefinition }{definitionDTO(d)}, nil
	})
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "changeRetentionBindings", Method: http.MethodPost, Path: path + "/{id}/bindings", Summary: "Attach, upgrade, roll back or detach a manual retention version on hosted repositories (admin only)", Tags: []string{"Retention"}, DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *struct {
		ID   string `path:"id" format:"uuid"`
		Body api.ChangeRetentionBindingsRequest
	}) (*struct{}, error) {
		lib, err := s.retentionLibrary(ctx)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		c, err := parseBindingChange(in.ID, in.Body)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		if err := lib.ChangeRetentionBindings(ctx, c); err != nil {
			return nil, toAPIError(ctx, err)
		}
		s.recordPrincipalAudit(ctx, "retention.bindings", "retention_definition", in.ID, "success", in.Body)
		return &struct{}{}, nil
	})
	huma.Register(s.humaAPI, huma.Operation{OperationID: "previewRetentionBindings", Method: http.MethodPost, Path: path + "/{id}/impact", Summary: "Compare cleanup candidates before changing policy bindings without issuing plans", Tags: []string{"Retention"}}, func(ctx context.Context, in *struct {
		ID   string `path:"id" format:"uuid"`
		Body api.ChangeRetentionBindingsRequest
	}) (*struct {
		Body api.RetentionBindingImpactList
	}, error) {
		if _, err := s.retentionLibrary(ctx); err != nil {
			return nil, toAPIError(ctx, err)
		}
		if s.retention == nil {
			return nil, toAPIError(ctx, domain.InvalidState("retention unavailable"))
		}
		c, err := parseBindingChange(in.ID, in.Body)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		result, err := s.retention.PreviewBindings(ctx, auth.PrincipalFrom(ctx), c)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		return &struct {
			Body api.RetentionBindingImpactList
		}{impactDTO(result)}, nil
	})
	huma.Register(s.humaAPI, huma.Operation{OperationID: "enqueueRetentionImpact", Method: http.MethodPost, Path: path + "/{id}/impact-jobs", DefaultStatus: http.StatusAccepted, Summary: "Queue a read-only retention binding comparison (admin only)", Tags: []string{"Retention"}}, func(ctx context.Context, in *struct {
		ID   string `path:"id" format:"uuid"`
		Body api.ChangeRetentionBindingsRequest
	}) (*jobOutput, error) {
		if err := s.requireOperations(ctx); err != nil {
			return nil, toAPIError(ctx, err)
		}
		if _, err := s.retentionLibrary(ctx); err != nil {
			return nil, toAPIError(ctx, err)
		}
		if s.retention == nil {
			return nil, toAPIError(ctx, domain.InvalidState("retention unavailable"))
		}
		c, err := parseBindingChange(in.ID, in.Body)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		raw, err := json.Marshal(spi.BindingImpactRequest(c))
		if err != nil {
			return nil, toAPIError(ctx, domain.Internal("encode impact request", err))
		}
		job, err := s.operations.EnqueueAsyncJob(ctx, domain.AsyncJob{Kind: domain.JobKindRetentionImpact, Payload: raw, CreatedBy: auth.PrincipalFrom(ctx).Username, MaxAttempts: 1})
		return asyncJobOutput(ctx, job, err)
	})
	huma.Register(s.humaAPI, huma.Operation{OperationID: "setRetentionArchive", Method: http.MethodPut, Path: path + "/{id}/archive", Summary: "Archive an unbound retention version or restore it (admin only)", Tags: []string{"Retention"}, DefaultStatus: http.StatusNoContent}, func(ctx context.Context, in *struct {
		ID   string `path:"id" format:"uuid"`
		Body api.SetRetentionArchiveRequest
	}) (*struct{}, error) {
		lib, err := s.retentionLibrary(ctx)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		id, err := domain.ParseRetentionDefinitionID(in.ID)
		if err != nil || id.IsZero() {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid retention definition"))
		}
		if err := lib.SetRetentionArchive(ctx, id, in.Body.Archived, in.Body.ExpectedRevision); err != nil {
			return nil, toAPIError(ctx, err)
		}
		action := "retention.archive"
		if !in.Body.Archived {
			action = "retention.reactivate"
		}
		s.recordPrincipalAudit(ctx, action, "retention_definition", id.String(), "success", in.Body)
		return &struct{}{}, nil
	})
	s.registerRetentionOverview(path)
	s.registerRecoveryBin(path)
}

func impactDTO(result []spi.BindingImpact) api.RetentionBindingImpactList {
	out := api.RetentionBindingImpactList{Total: len(result), Items: make([]api.RetentionBindingImpact, 0, len(result))}
	for _, r := range result {
		out.Items = append(out.Items, api.RetentionBindingImpact{
			RepoID: r.RepoID.String(), Status: r.Status, PausesSchedule: r.PausesSchedule,
			Before: r.Before, After: r.After, Added: r.Added, Removed: r.Removed, Bytes: r.Bytes, Guarded: r.Guarded,
			AddedSample: r.AddedSample, RemovedSample: r.RemovedSample,
		})
	}
	return out
}

func mapImpactJob(j domain.AsyncJob) *api.BindingImpactJob {
	var input spi.BindingImpactRequest
	if json.Unmarshal(j.Payload, &input) != nil {
		return nil
	}
	change := api.ChangeRetentionBindingsRequest{Action: "attach"}
	if input.Detach {
		change.Action = "detach"
	}
	if !input.PreviousID.IsZero() {
		change.PreviousID = input.PreviousID.String()
	}
	for _, id := range input.Repositories {
		change.RepoIDs = append(change.RepoIDs, id.String())
	}
	out := &api.BindingImpactJob{DefinitionID: input.DefinitionID.String(), Change: change}
	var p spi.BindingImpactResult
	if json.Unmarshal(j.Result, &p) == nil {
		out.Completed = p.Completed
		if j.Status == domain.JobStatusSucceeded && len(p.Items) > 0 && len(p.Items) == len(input.Repositories) {
			report := impactDTO(p.Items)
			out.Report = &report
		}
	}
	return out
}

func parseBindingChange(rawID string, b api.ChangeRetentionBindingsRequest) (domain.RetentionBindingChange, error) {
	id, err := domain.ParseRetentionDefinitionID(rawID)
	if err != nil || id.IsZero() {
		return domain.RetentionBindingChange{}, domain.InvalidInput("invalid retention definition")
	}

	if len(b.RepoIDs) == 0 || (b.Action != "attach" && b.Action != "detach") {
		return domain.RetentionBindingChange{}, domain.InvalidInput("provide repositories and a binding action")
	}
	c := domain.RetentionBindingChange{DefinitionID: id, Detach: b.Action == "detach"}
	if b.PreviousID != "" {
		c.PreviousID, err = domain.ParseRetentionDefinitionID(b.PreviousID)
		if err != nil || c.PreviousID.IsZero() || c.PreviousID == id || c.Detach {
			return domain.RetentionBindingChange{}, domain.InvalidInput("invalid previous binding")
		}
	}
	seen := make(map[domain.RepoID]bool)
	for _, raw := range b.RepoIDs {
		repo, err := domain.ParseRepoID(raw)
		if err != nil || repo.IsZero() || seen[repo] {
			return domain.RetentionBindingChange{}, domain.InvalidInput("invalid or duplicate repository")
		}
		seen[repo] = true
		c.Repositories = append(c.Repositories, repo)
	}
	return c, nil
}
