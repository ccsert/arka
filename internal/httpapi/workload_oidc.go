package httpapi

import (
	"context"
	"net/http"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

type workloadProviderPath struct {
	ID string `path:"id" format:"uuid"`
}

type workloadProviderOutput struct {
	Body api.WorkloadOIDCProvider
}

func (s *Server) requireWorkloadOIDCAdmin(ctx context.Context) error {
	if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
		return err
	}
	if s.workloadOIDC == nil {
		return domain.InvalidState("workload OIDC providers are unavailable")
	}
	return nil
}

func (s *Server) registerWorkloadOIDCRoutes() {
	const path = "/api/v1/auth/workload-providers"
	adminOperation := func(id, method, suffix, summary string, status int) huma.Operation {
		return huma.Operation{
			OperationID: id, Method: method, Path: path + suffix, Summary: summary, DefaultStatus: status,
			Tags: []string{"Auth"}, Security: []map[string][]string{{"bearerAuth": {}}, {"basicAuth": {}}},
		}
	}

	huma.Register(s.humaAPI, adminOperation("listWorkloadOIDCProviders", http.MethodGet, "", "List workload OIDC providers", http.StatusOK),
		func(ctx context.Context, _ *struct{}) (*struct{ Body api.WorkloadOIDCProviderList }, error) {
			if err := s.requireWorkloadOIDCAdmin(ctx); err != nil {
				return nil, toAPIError(ctx, err)
			}
			providers, err := s.workloadOIDC.ListWorkloadOIDCProviders(ctx)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			items := make([]api.WorkloadOIDCProvider, 0, len(providers))
			for _, p := range providers {
				items = append(items, mapWorkloadOIDCProvider(p))
			}
			return &struct{ Body api.WorkloadOIDCProviderList }{Body: api.WorkloadOIDCProviderList{Items: items, Total: len(items)}}, nil
		})

	huma.Register(s.humaAPI, adminOperation("createWorkloadOIDCProvider", http.MethodPost, "", "Create a workload OIDC provider", http.StatusCreated),
		func(ctx context.Context, in *struct {
			Body api.CreateWorkloadOIDCProviderRequest
		}) (*workloadProviderOutput, error) {
			if err := s.requireWorkloadOIDCAdmin(ctx); err != nil {
				return nil, toAPIError(ctx, err)
			}
			b := in.Body
			user, err := parseSecurityID(b.PrincipalUserID, domain.ParseUserID)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			p := domain.WorkloadOIDCProvider{
				ID: domain.NewWorkloadOIDCProviderID(), Name: b.Name, IssuerURL: b.IssuerURL, Audience: b.Audience,
				JWKSURL: b.JWKSURL, SubjectPattern: b.SubjectPattern, ClaimMatches: b.ClaimMatches, PrincipalUserID: user,
				Scopes: b.Scopes, MaxTTLSeconds: auth.DefaultWorkloadOIDCTTL, Enabled: true,
			}
			if b.Enabled != nil {
				p.Enabled = *b.Enabled
			}
			if b.MaxTTLSeconds != nil {
				p.MaxTTLSeconds = *b.MaxTTLSeconds
			}
			if err := auth.ValidateWorkloadOIDCProvider(p); err != nil {
				return nil, toAPIError(ctx, err)
			}
			out, err := workloadProviderResponse(ctx, s.workloadOIDC.CreateWorkloadOIDCProvider, p)
			if err == nil && out != nil {
				en := out.Body.Enabled
				s.recordPrincipalAudit(ctx, "workload_oidc.provider.create", "workload_oidc_provider", out.Body.ID, "success", idpAuditDetail{
					ResourceName: out.Body.Name, IssuerURL: out.Body.IssuerURL, Enabled: &en,
					ClientIP: auth.ClientIPFrom(ctx), AuthMethod: auth.PrincipalFrom(ctx).AuthMethod,
				})
			}
			return out, err
		})

	huma.Register(s.humaAPI, adminOperation("getWorkloadOIDCProvider", http.MethodGet, "/{id}", "Get a workload OIDC provider", http.StatusOK),
		func(ctx context.Context, in *workloadProviderPath) (*workloadProviderOutput, error) {
			p, err := s.getWorkloadOIDCProvider(ctx, in.ID)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			return &workloadProviderOutput{Body: mapWorkloadOIDCProvider(p)}, nil
		})

	huma.Register(s.humaAPI, adminOperation("updateWorkloadOIDCProvider", http.MethodPatch, "/{id}", "Update a workload OIDC provider", http.StatusOK),
		func(ctx context.Context, in *struct {
			ID   string `path:"id" format:"uuid"`
			Body api.UpdateWorkloadOIDCProviderRequest
		}) (*workloadProviderOutput, error) {
			p, err := s.getWorkloadOIDCProvider(ctx, in.ID)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			if err := patchWorkloadOIDCProvider(&p, in.Body); err != nil {
				return nil, toAPIError(ctx, err)
			}
			out, err := workloadProviderResponse(ctx, s.workloadOIDC.UpdateWorkloadOIDCProvider, p)
			if err == nil && out != nil {
				en := out.Body.Enabled
				s.recordPrincipalAudit(ctx, "workload_oidc.provider.update", "workload_oidc_provider", out.Body.ID, "success", idpAuditDetail{
					ResourceName: out.Body.Name, IssuerURL: out.Body.IssuerURL, Enabled: &en,
					ClientIP: auth.ClientIPFrom(ctx), AuthMethod: auth.PrincipalFrom(ctx).AuthMethod,
				})
			}
			return out, err
		})

	huma.Register(s.humaAPI, adminOperation("deleteWorkloadOIDCProvider", http.MethodDelete, "/{id}", "Delete a workload OIDC provider", http.StatusNoContent),
		func(ctx context.Context, in *workloadProviderPath) (*struct{}, error) {
			if err := s.requireWorkloadOIDCAdmin(ctx); err != nil {
				return nil, toAPIError(ctx, err)
			}
			id, err := parseSecurityID(in.ID, domain.ParseWorkloadOIDCProviderID)
			if err == nil {
				err = s.workloadOIDC.DeleteWorkloadOIDCProvider(ctx, id)
			}
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			s.recordPrincipalAudit(ctx, "workload_oidc.provider.delete", "workload_oidc_provider", id.String(), "success", idpAuditDetail{
				ClientIP: auth.ClientIPFrom(ctx), AuthMethod: auth.PrincipalFrom(ctx).AuthMethod,
			})
			return &struct{}{}, nil
		})

	type exchangeOutput struct {
		CacheControl string `header:"Cache-Control"`
		Body         api.ExchangeWorkloadOIDCTokenResponse
	}
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "exchangeWorkloadOIDCToken", Method: http.MethodPost, Path: "/api/v1/auth/oidc/exchange",
		Summary: "Exchange a workload OIDC JWT for an Arka API token", Tags: []string{"Auth"}, MaxBodyBytes: 80 << 10,
	}, func(ctx context.Context, in *struct {
		Body api.ExchangeWorkloadOIDCTokenRequest
	}) (*exchangeOutput, error) {
		if s.oidc == nil {
			return nil, toAPIError(ctx, domain.InvalidState("workload OIDC exchange is unavailable"))
		}
		b := in.Body
		issued, err := s.oidc.ExchangeWorkloadToken(ctx, s.workloadOIDC, auth.WorkloadOIDCExchange{
			Provider: b.Provider, JWT: b.JWT, Scopes: b.Scopes, TTLSeconds: b.TTLSeconds,
		})
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		return &exchangeOutput{CacheControl: "no-store", Body: api.ExchangeWorkloadOIDCTokenResponse{
			Token: issued.Token, TokenType: "Bearer", ExpiresAt: issued.ExpiresAt,
			Scopes: issued.Scopes, Username: issued.Username, Provider: issued.Provider,
		}}, nil
	})
}

func (s *Server) getWorkloadOIDCProvider(ctx context.Context, rawID string) (domain.WorkloadOIDCProvider, error) {
	if err := s.requireWorkloadOIDCAdmin(ctx); err != nil {
		return domain.WorkloadOIDCProvider{}, err
	}
	id, err := parseSecurityID(rawID, domain.ParseWorkloadOIDCProviderID)
	if err != nil {
		return domain.WorkloadOIDCProvider{}, err
	}
	return s.workloadOIDC.GetWorkloadOIDCProvider(ctx, id)
}

func workloadProviderResponse(ctx context.Context, save func(context.Context, domain.WorkloadOIDCProvider) (domain.WorkloadOIDCProvider, error), p domain.WorkloadOIDCProvider) (*workloadProviderOutput, error) {
	stored, err := save(ctx, p)
	if err != nil {
		return nil, toAPIError(ctx, err)
	}
	return &workloadProviderOutput{Body: mapWorkloadOIDCProvider(stored)}, nil
}

func patchWorkloadOIDCProvider(p *domain.WorkloadOIDCProvider, patch api.UpdateWorkloadOIDCProviderRequest) error {
	if patch.Name != nil {
		p.Name = *patch.Name
	}
	if patch.IssuerURL != nil {
		p.IssuerURL = *patch.IssuerURL
	}
	if patch.Audience != nil {
		p.Audience = *patch.Audience
	}
	if patch.JWKSURL != nil {
		p.JWKSURL = *patch.JWKSURL
	}
	if patch.SubjectPattern != nil {
		p.SubjectPattern = *patch.SubjectPattern
	}
	if patch.ClaimMatches != nil {
		p.ClaimMatches = *patch.ClaimMatches
	}
	if patch.PrincipalUserID != nil {
		var err error
		p.PrincipalUserID, err = parseSecurityID(*patch.PrincipalUserID, domain.ParseUserID)
		if err != nil {
			return err
		}
	}
	if patch.Scopes != nil {
		p.Scopes = patch.Scopes
	}
	if patch.MaxTTLSeconds != nil {
		p.MaxTTLSeconds = *patch.MaxTTLSeconds
	}
	if patch.Enabled != nil {
		p.Enabled = *patch.Enabled
	}
	return auth.ValidateWorkloadOIDCProvider(*p)
}

func mapWorkloadOIDCProvider(p domain.WorkloadOIDCProvider) api.WorkloadOIDCProvider {
	return api.WorkloadOIDCProvider{
		ID: p.ID.String(), Name: p.Name, IssuerURL: p.IssuerURL, Audience: p.Audience, JWKSURL: p.JWKSURL,
		SubjectPattern: p.SubjectPattern, ClaimMatches: p.ClaimMatches, PrincipalUserID: p.PrincipalUserID.String(),
		Scopes: p.Scopes, MaxTTLSeconds: p.MaxTTLSeconds, Enabled: p.Enabled, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
	}
}
