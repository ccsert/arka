package httpapi

import (
	"context"
	"net/http"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

func (s *Server) registerRecoveryBin(path string) {
	huma.Register(s.humaAPI, huma.Operation{OperationID: "listRecoveryBatches", Method: http.MethodGet, Path: path + "/recycle-bin", Summary: "Find protected deletion batches across repositories, earliest expiry first (admin only)", Tags: []string{"Retention"}}, func(ctx context.Context, in *struct {
		Q                  string `query:"q" maxLength:"1024" doc:"Literal substring of repository, plan ID, target or deleted path"`
		RepoID             string `query:"repoId" format:"uuid"`
		Source             string `query:"source" enum:"scheduled,manual,file,directory,tags"`
		ExpiresWithinHours int    `query:"expiresWithinHours" minimum:"0" maximum:"720" default:"0" doc:"Zero includes all active batches"`
		Limit              int    `query:"limit" minimum:"1" maximum:"100" default:"20"`
		Offset             int    `query:"offset" minimum:"0" default:"0"`
	}) (*struct{ Body api.RecoveryPage }, error) {
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		store, ok := s.enterprise.(spi.RecoveryBinStore)
		if !ok {
			return nil, toAPIError(ctx, domain.InvalidState("recycle bin unavailable"))
		}
		filter := domain.RecoveryFilter{Query: strings.TrimSpace(in.Q), Source: in.Source, ExpiresWithinHours: in.ExpiresWithinHours, Limit: in.Limit, Offset: in.Offset}
		if in.RepoID != "" {
			id, err := domain.ParseRepoID(in.RepoID)
			if err != nil || id.IsZero() {
				return nil, toAPIError(ctx, domain.InvalidInput("invalid repository id"))
			}
			filter.RepoID = &id
		}
		page, err := store.ListRecoveryBatches(ctx, filter)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		body := api.RecoveryPage{Items: make([]api.RecoveryEntry, 0, len(page.Items)), Total: page.Total, Expiring: page.Expiring, Files: page.Files, LogicalBytes: page.LogicalBytes, HeldBytes: page.HeldBytes, SharedBytes: page.SharedBytes}
		for _, r := range page.Items {
			body.Items = append(body.Items, api.RecoveryEntry{PlanID: r.PlanID.String(), RepoID: r.RepoID.String(), Name: r.Name, Format: r.Format, Source: r.Source, Target: r.Target, MatchedPath: r.MatchedPath, RecordedAt: r.RecordedAt, RecoverUntil: r.RecoverUntil, Files: r.Files, LogicalBytes: r.LogicalBytes})
		}
		return &struct{ Body api.RecoveryPage }{body}, nil
	})
}
