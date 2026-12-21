package httpapi

import (
	"context"
	"net/http"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

type signingKeyPath struct {
	ID string `path:"id" format:"uuid"`
}

func (s *Server) registerSigningKeyRoutes() {
	const path = "/security/signing-keys"
	huma.Register(s.humaAPI, securityOp("listSigningKeys", http.MethodGet, path, "List signing keys", 200),
		func(ctx context.Context, _ *struct{}) (*securityBody[api.SigningKeyList], error) {
			if err := s.requireSecurityAdmin(ctx); err != nil {
				return nil, toAPIError(ctx, err)
			}
			keys, err := s.security.ListSigningKeys(ctx)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			return &securityBody[api.SigningKeyList]{Body: api.SigningKeyList{Items: mapSecurityItems(keys, mapSigningKey), Total: int64(len(keys))}}, nil
		})
	huma.Register(s.humaAPI, securityOp("generateSigningKey", http.MethodPost, path+"/generate", "Generate a managed signing key", 201),
		func(ctx context.Context, in *securityBody[api.GenerateSigningKeyRequest]) (*securityBody[api.SigningKey], error) {
			if err := s.requireSecurityAdmin(ctx); err != nil {
				return nil, toAPIError(ctx, err)
			}
			if s.signingService == nil {
				return nil, toAPIError(ctx, domain.StorageError("signing service unavailable", nil))
			}
			var repo *domain.RepoID
			if in.Body.RepoID != "" {
				repository, err := s.securityRepository(ctx, in.Body.RepoID, domain.PermAdmin, "", false)
				if err != nil {
					return nil, toAPIError(ctx, err)
				}
				repo = &repository.ID
			}
			generate := s.signingService.Generate
			if in.Body.Staged {
				generate = s.signingService.Stage
			}
			key, err := generate(ctx, in.Body.Name, in.Body.Algorithm, repo)
			if err == nil {
				s.recordPrincipalAudit(ctx, "signing_key.generate", "signing_key", key.ID.String(), "success", signingKeyAuditDetail{
					ResourceName: key.Name, Algorithm: key.Algorithm, Staged: in.Body.Staged, RepoID: in.Body.RepoID,
					ClientIP: auth.ClientIPFrom(ctx), AuthMethod: auth.PrincipalFrom(ctx).AuthMethod,
				})
			}
			return securityResponse(ctx, key, err, mapSigningKey)
		})
	huma.Register(s.humaAPI, securityOp("activateSigningKey", http.MethodPost, path+"/{id}/activate", "Activate a repository signing key atomically", 200),
		func(ctx context.Context, in *signingKeyPath) (*securityBody[api.SigningKey], error) {
			if err := s.requireSecurityAdmin(ctx); err != nil {
				return nil, toAPIError(ctx, err)
			}
			if s.signingService == nil {
				return nil, toAPIError(ctx, domain.StorageError("signing service unavailable", nil))
			}
			id, err := parseSecurityID(in.ID, domain.ParseSigningKeyID)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			key, err := s.signingService.Activate(ctx, id)
			if err == nil {
				s.recordPrincipalAudit(ctx, "signing_key.activate", "signing_key", key.ID.String(), "success", signingKeyAuditDetail{
					ResourceName: key.Name, Algorithm: key.Algorithm,
					ClientIP: auth.ClientIPFrom(ctx), AuthMethod: auth.PrincipalFrom(ctx).AuthMethod,
				})
			}
			return securityResponse(ctx, key, err, mapSigningKey)
		})
	huma.Register(s.humaAPI, securityOp("getSigningPublicKey", http.MethodGet, path+"/{id}/public-key", "Get public signing key material", 200),
		func(ctx context.Context, in *signingKeyPath) (*securityBody[api.SigningPublicKey], error) {
			if err := s.securityAvailable(); err != nil {
				return nil, toAPIError(ctx, err)
			}
			id, err := parseSecurityID(in.ID, domain.ParseSigningKeyID)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			key, err := s.security.GetSigningKey(ctx, id)
			return securityResponse(ctx, key, err, mapSigningPublicKey)
		})
	huma.Register(s.humaAPI, securityOp("deleteSigningKey", http.MethodDelete, path+"/{id}", "Delete a managed signing key", 204),
		func(ctx context.Context, in *signingKeyPath) (*struct{}, error) {
			if err := s.requireSecurityAdmin(ctx); err != nil {
				return nil, toAPIError(ctx, err)
			}
			id, err := parseSecurityID(in.ID, domain.ParseSigningKeyID)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			if err := s.security.DeleteSigningKey(ctx, id); err != nil {
				return nil, toAPIError(ctx, err)
			}
			s.recordPrincipalAudit(ctx, "signing_key.delete", "signing_key", id.String(), "success", signingKeyAuditDetail{
				ClientIP: auth.ClientIPFrom(ctx), AuthMethod: auth.PrincipalFrom(ctx).AuthMethod,
			})
			return &struct{}{}, nil
		})
}
