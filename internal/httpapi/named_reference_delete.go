package httpapi

import (
	"context"
	"net/http"

	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

func (s *Server) registerNamedReferenceDelete() {
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "deleteRepositoryNamedReferences", Method: http.MethodPost,
		Path:          "/api/v1/repositories/{id}/named-references/delete",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Atomically delete exact mutable references if their reviewed digests are unchanged",
		Tags:          []string{"Artifacts"},
	}, func(ctx context.Context, input *struct {
		ID   string `path:"id" format:"uuid"`
		Body api.DeleteRepositoryNamedReferencesRequest
	}) (*struct{}, error) {
		id, err := domain.ParseRepoID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid repository id"))
		}
		repo, err := s.kernel.Store().GetRepository(ctx, id)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		items := make([]core.NamedReferenceVersion, 0, len(input.Body.Items))
		for _, item := range input.Body.Items {
			items = append(items, core.NamedReferenceVersion(item))
		}
		if err := s.kernel.DeleteNamedReferences(ctx, repo, input.Body.Subject, items, input.Body.RecoveryDays); err != nil {
			return nil, toAPIError(ctx, err)
		}
		return &struct{}{}, nil
	})
}
