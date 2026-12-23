package httpapi

import (
	"context"
	"net/http"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

func (s *Server) registerDirectoryDeleteRoutes() {
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "previewDirectoryDelete",
		Method:      http.MethodPost, Path: "/api/v1/repositories/{id}/directories/delete-preview",
		Summary: "Preview deletion of assets under a hosted repository directory",
		Tags:    []string{"Artifacts"},
	}, func(ctx context.Context, input *api.PreviewDirectoryDeleteInput) (*struct {
		Body api.DirectoryDeletePreviewResponse
	}, error) {
		id, err := domain.ParseRepoID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid repository id"))
		}
		p, err := s.kernel.PreviewDirectoryDelete(ctx, auth.PrincipalFrom(ctx), id, input.Body.Prefix)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		return &struct {
			Body api.DirectoryDeletePreviewResponse
		}{Body: api.DirectoryDeletePreviewResponse{
			Fingerprint: p.Fingerprint, RecoveryDays: p.RecoveryDays, Prefix: p.Prefix, MatchedCount: p.MatchedCount, CompanionCount: p.CompanionCount, TotalBytes: p.TotalBytes,
			SamplePaths: p.SamplePaths, DeniedCount: p.DeniedCount, Allowed: p.Allowed,
		}}, nil
	})
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "deleteRepositoryDirectory",
		Method:      http.MethodPost, Path: "/api/v1/repositories/{id}/directories/delete",
		Summary: "Confirm and atomically delete assets under a hosted repository directory",
		Tags:    []string{"Artifacts"},
	}, func(ctx context.Context, input *api.DeleteDirectoryInput) (*struct{ Body api.DirectoryDeleteResponse }, error) {
		id, err := domain.ParseRepoID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid repository id"))
		}
		result, err := s.kernel.DeleteDirectory(ctx, auth.PrincipalFrom(ctx), id, input.Body.Prefix, input.Body.ConfirmPrefix, core.DirectoryReview{Fingerprint: input.Body.ExpectedFingerprint, RecoveryDays: input.Body.RecoveryDays})
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		return &struct{ Body api.DirectoryDeleteResponse }{Body: api.DirectoryDeleteResponse{
			Prefix: result.Prefix, DeletedCount: result.DeletedCount, DeletedBytes: result.DeletedBytes,
		}}, nil
	})
}
