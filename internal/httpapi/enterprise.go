package httpapi

import (
	"context"
	"net/http"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/retention"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

func (s *Server) registerEnterpriseRoutes() {
	// --- Webhooks ---
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "listWebhooks",
		Method:      http.MethodGet,
		Path:        "/api/v1/webhooks",
		Summary:     "List configured event webhooks (admin only)",
		Tags:        []string{"Webhooks"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body api.WebhookList }, error) {
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		if s.enterprise == nil {
			return nil, toAPIError(ctx, domain.InvalidState("enterprise store not configured"))
		}
		list, err := s.enterprise.ListWebhooks(ctx)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		items := make([]api.Webhook, 0, len(list))
		for _, wh := range list {
			items = append(items, mapWebhook(wh))
		}
		return &struct{ Body api.WebhookList }{Body: api.WebhookList{Items: items, Total: len(items)}}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID:   "createWebhook",
		Method:        http.MethodPost,
		Path:          "/api/v1/webhooks",
		Summary:       "Create a domain event webhook subscription (admin only)",
		DefaultStatus: http.StatusCreated,
		Tags:          []string{"Webhooks"},
	}, func(ctx context.Context, input *struct{ Body api.CreateWebhookRequest }) (*struct{ Body api.Webhook }, error) {
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		if s.enterprise == nil {
			return nil, toAPIError(ctx, domain.InvalidState("enterprise store not configured"))
		}
		enabled := true
		if input.Body.Enabled != nil {
			enabled = *input.Body.Enabled
		}
		created, err := s.enterprise.CreateWebhook(ctx, domain.Webhook{
			ID:      domain.NewWebhookID(),
			Name:    input.Body.Name,
			URL:     input.Body.URL,
			Secret:  input.Body.Secret,
			Events:  input.Body.Events,
			Enabled: enabled,
		})
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		return &struct{ Body api.Webhook }{Body: mapWebhook(created)}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID:   "deleteWebhook",
		Method:        http.MethodDelete,
		Path:          "/api/v1/webhooks/{id}",
		Summary:       "Delete a webhook subscription (admin only)",
		DefaultStatus: http.StatusNoContent,
		Tags:          []string{"Webhooks"},
	}, func(ctx context.Context, input *struct {
		ID string `path:"id" format:"uuid"`
	}) (*struct{}, error) {
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		id, err := domain.ParseWebhookID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid webhook id"))
		}
		if err := s.enterprise.DeleteWebhook(ctx, id); err != nil {
			return nil, toAPIError(ctx, err)
		}
		return &struct{}{}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "listWebhookDeliveries",
		Method:      http.MethodGet,
		Path:        "/api/v1/webhooks/{id}/deliveries",
		Summary:     "List recent delivery attempts for a webhook (admin only)",
		Tags:        []string{"Webhooks"},
	}, func(ctx context.Context, input *struct {
		ID    string `path:"id" format:"uuid"`
		Limit int    `query:"limit" default:"50" minimum:"1" maximum:"200"`
	}) (*struct{ Body api.WebhookDeliveryList }, error) {
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		id, err := domain.ParseWebhookID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid webhook id"))
		}
		deliveries, err := s.enterprise.ListWebhookDeliveries(ctx, id, input.Limit)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		items := make([]api.WebhookDelivery, 0, len(deliveries))
		for _, d := range deliveries {
			items = append(items, mapWebhookDelivery(d))
		}
		return &struct{ Body api.WebhookDeliveryList }{Body: api.WebhookDeliveryList{Items: items, Total: len(items)}}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "replayWebhookDelivery",
		Method:      http.MethodPost,
		Path:        "/api/v1/webhook-deliveries/{id}/replay",
		Summary:     "Replay a recorded webhook delivery (admin only)",
		Tags:        []string{"Webhooks"},
	}, func(ctx context.Context, input *struct {
		ID string `path:"id" format:"uuid"`
	}) (*struct{ Body api.WebhookDelivery }, error) {
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		if s.webhooks == nil {
			return nil, toAPIError(ctx, domain.InvalidState("webhook dispatcher not configured"))
		}
		id, err := domain.ParseWebhookDeliveryID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid delivery id"))
		}
		d, err := s.webhooks.ReplayDelivery(ctx, id)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		return &struct{ Body api.WebhookDelivery }{Body: mapWebhookDelivery(d)}, nil
	})

	// --- Retention & Blob GC ---
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "getRepositoryRetention",
		Method:      http.MethodGet,
		Path:        "/api/v1/repositories/{id}/retention",
		Summary:     "Get retention policy for a repository (admin only)",
		Tags:        []string{"Retention"},
	}, func(ctx context.Context, input *struct {
		ID string `path:"id" format:"uuid"`
	}) (*struct{ Body api.RetentionPolicy }, error) {
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		repoID, err := domain.ParseRepoID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid repository id"))
		}
		pol, err := s.enterprise.GetRetentionPolicyByRepo(ctx, repoID)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		return s.retentionPolicyOutput(ctx, pol)
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "upsertRepositoryRetention",
		Method:      http.MethodPut,
		Path:        "/api/v1/repositories/{id}/retention",
		Summary:     "Configure or update retention policy for a repository (admin only)",
		Tags:        []string{"Retention"},
	}, func(ctx context.Context, input *struct {
		ID   string `path:"id" format:"uuid"`
		Body api.UpsertRetentionPolicyRequest
	}) (*struct{ Body api.RetentionPolicy }, error) {
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		repoID, err := domain.ParseRepoID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid repository id"))
		}
		policy := domain.RetentionPolicy{
			ID:               domain.NewRetentionPolicyID(),
			RepoID:           repoID,
			Enabled:          input.Body.Enabled,
			MaxAgeDays:       input.Body.MaxAgeDays,
			KeepLastVersions: input.Body.KeepLastVersions,
			PathPrefix:       input.Body.PathPrefix,
			IncludeRegex:     input.Body.IncludeRegex,
			ExcludeRegex:     input.Body.ExcludeRegex,
			MinSizeBytes:     input.Body.MinSizeBytes,
		}
		if err := retention.ValidatePolicyPatterns(policy); err != nil {
			return nil, toAPIError(ctx, err)
		}
		pol, err := s.enterprise.UpsertRetentionPolicy(ctx, policy)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		return s.retentionPolicyOutput(ctx, pol)
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "runRepositoryRetention",
		Method:      http.MethodPost,
		Path:        "/api/v1/repositories/{id}/retention/run",
		Summary:     "Execute or dry-run retention policy on a repository (admin only)",
		Tags:        []string{"Retention"},
	}, func(ctx context.Context, input *struct {
		ID   string `path:"id" format:"uuid"`
		Body api.RetentionRunRequest
	}) (*struct{ Body api.RetentionRunResult }, error) {
		if s.retention == nil {
			return nil, toAPIError(ctx, domain.InvalidState("retention service not configured"))
		}
		repoID, err := domain.ParseRepoID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid repository id"))
		}
		res, err := s.retention.RunRepositoryRetention(ctx, auth.PrincipalFrom(ctx), repoID, input.Body.DryRun)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		paths := res.DeletedPaths
		if paths == nil {
			paths = []string{}
		}
		var semantic *api.RetentionSemanticSummary
		if summary := res.Semantic; summary != nil {
			semantic = &api.RetentionSemanticSummary{
				Grouping: string(summary.Grouping), RetainedGroups: summary.RetainedGroups,
				DeletedGroups: summary.DeletedGroups, ProtectedSharedLayers: summary.ProtectedSharedLayers,
			}
		}
		return &struct{ Body api.RetentionRunResult }{
			Body: api.RetentionRunResult{
				Semantic:       semantic,
				RepoID:         res.RepoID.String(),
				DryRun:         res.DryRun,
				EvaluatedCount: res.EvaluatedCount,
				DeletedAssets:  res.DeletedAssets,
				ReclaimedBytes: res.ReclaimedBytes,
				DeletedPaths:   paths,
			},
		}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "runBlobGC",
		Method:      http.MethodPost,
		Path:        "/api/v1/storage/gc",
		Summary:     "Run or dry-run race-safe unreferenced blob garbage collection (admin only)",
		Tags:        []string{"Storage"},
	}, func(ctx context.Context, input *struct{ Body api.BlobGCRequest }) (*struct{ Body api.BlobGCResult }, error) {
		if s.retention == nil {
			return nil, toAPIError(ctx, domain.InvalidState("retention service not configured"))
		}
		res, err := s.retention.RunBlobGC(ctx, auth.PrincipalFrom(ctx), input.Body.DryRun, input.Body.Limit)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		return &struct{ Body api.BlobGCResult }{
			Body: api.BlobGCResult{
				DryRun:         res.DryRun,
				OrphanedBlobs:  res.OrphanedBlobs,
				DeletedBlobs:   res.DeletedBlobs,
				ReclaimedBytes: res.ReclaimedBytes,
			},
		}, nil
	})

	// --- OIDC ---
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "listOIDCProviders",
		Method:      http.MethodGet,
		Path:        "/api/v1/auth/oidc/providers",
		Summary:     "List configured OIDC identity providers",
		Tags:        []string{"Auth"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body api.OIDCProviderList }, error) {
		if s.enterprise == nil {
			return &struct{ Body api.OIDCProviderList }{Body: api.OIDCProviderList{Items: []api.OIDCProvider{}, Total: 0}}, nil
		}
		list, err := s.enterprise.ListOIDCProviders(ctx)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		p := auth.PrincipalFrom(ctx)
		isAdmin := p.Authenticated && p.Role == domain.RoleAdmin
		items := make([]api.OIDCProvider, 0, len(list))
		for _, prov := range list {
			if !isAdmin && !prov.Enabled {
				continue
			}
			items = append(items, mapOIDCProvider(prov))
		}
		return &struct{ Body api.OIDCProviderList }{Body: api.OIDCProviderList{Items: items, Total: len(items)}}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "upsertOIDCProvider",
		Method:      http.MethodPost,
		Path:        "/api/v1/auth/oidc/providers",
		Summary:     "Create or update an OIDC identity provider (admin only)",
		Tags:        []string{"Auth"},
	}, func(ctx context.Context, input *struct{ Body api.UpsertOIDCProviderRequest }) (*struct{ Body api.OIDCProvider }, error) {
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		enabled := true
		if input.Body.Enabled != nil {
			enabled = *input.Body.Enabled
		}
		role := domain.RoleMember
		if input.Body.DefaultRole != "" {
			role = domain.Role(input.Body.DefaultRole)
		}
		saved, err := s.enterprise.UpsertOIDCProvider(ctx, domain.OIDCProvider{
			ID:           domain.NewOIDCProviderID(),
			Name:         input.Body.Name,
			IssuerURL:    input.Body.IssuerURL,
			ClientID:     input.Body.ClientID,
			ClientSecret: input.Body.ClientSecret,
			RedirectURL:  input.Body.RedirectURL,
			Scopes:       input.Body.Scopes,
			DefaultRole:  role,
			AdminGroups:  input.Body.AdminGroups,
			Enabled:      enabled,
		})
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		return &struct{ Body api.OIDCProvider }{Body: mapOIDCProvider(saved)}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID:   "deleteOIDCProvider",
		Method:        http.MethodDelete,
		Path:          "/api/v1/auth/oidc/providers/{id}",
		Summary:       "Delete an OIDC provider (admin only)",
		DefaultStatus: http.StatusNoContent,
		Tags:          []string{"Auth"},
	}, func(ctx context.Context, input *struct {
		ID string `path:"id" format:"uuid"`
	}) (*struct{}, error) {
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		id, err := domain.ParseOIDCProviderID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid oidc provider id"))
		}
		if err := s.enterprise.DeleteOIDCProvider(ctx, id); err != nil {
			return nil, toAPIError(ctx, err)
		}
		return &struct{}{}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "startOIDCLogin",
		Method:      http.MethodGet,
		Path:        "/api/v1/auth/oidc/{provider}/start",
		Summary:     "Start OIDC Authorization Code + PKCE login flow",
		Tags:        []string{"Auth"},
	}, func(ctx context.Context, input *struct {
		Provider string `path:"provider" minLength:"1"`
	}) (*struct{ Body api.OIDCStartLoginResponse }, error) {
		if s.oidc == nil {
			return nil, toAPIError(ctx, domain.InvalidState("oidc service not configured"))
		}
		authURL, state, err := s.oidc.StartLogin(ctx, input.Provider)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		return &struct{ Body api.OIDCStartLoginResponse }{
			Body: api.OIDCStartLoginResponse{
				AuthorizationURL: authURL,
				State:            state,
			},
		}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "completeOIDCCallback",
		Method:      http.MethodPost,
		Path:        "/api/v1/auth/oidc/{provider}/callback",
		Summary:     "Exchange OIDC authorization code with PKCE and mint Arka session token",
		Tags:        []string{"Auth"},
	}, func(ctx context.Context, input *struct {
		Provider string `path:"provider" minLength:"1"`
		Body     api.OIDCCallbackRequest
	}) (*struct{ Body api.LoginResponse }, error) {
		if s.oidc == nil {
			return nil, toAPIError(ctx, domain.InvalidState("oidc service not configured"))
		}
		u, tok, exp, err := s.oidc.CompleteCallback(ctx, input.Provider, input.Body.Code, input.Body.State)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		return &struct{ Body api.LoginResponse }{
			Body: api.LoginResponse{
				Token:     tok,
				ExpiresAt: exp,
				User:      mapUser(u),
			},
		}, nil
	})
}

func mapWebhook(wh domain.Webhook) api.Webhook {
	evs := wh.Events
	if evs == nil {
		evs = []string{}
	}
	return api.Webhook{
		ID:        wh.ID.String(),
		Name:      wh.Name,
		URL:       publicConfigURL(wh.URL),
		HasSecret: wh.Secret != "",
		Events:    evs,
		Enabled:   wh.Enabled,
		CreatedAt: wh.CreatedAt,
		UpdatedAt: wh.UpdatedAt,
	}
}

func mapWebhookDelivery(d domain.WebhookDelivery) api.WebhookDelivery {
	return api.WebhookDelivery{
		ID:           d.ID.String(),
		WebhookID:    d.WebhookID.String(),
		EventAction:  d.EventAction,
		Payload:      d.Payload,
		StatusCode:   d.StatusCode,
		Success:      d.Success,
		ErrorMessage: d.ErrorMessage,
		DurationMs:   d.DurationMs,
		CreatedAt:    d.CreatedAt,
	}
}

func (s *Server) retentionPolicyOutput(ctx context.Context, p domain.RetentionPolicy) (*struct{ Body api.RetentionPolicy }, error) {
	repo, err := s.kernel.Store().GetRepository(ctx, p.RepoID)
	if err != nil {
		return nil, toAPIError(ctx, err)
	}
	return &struct{ Body api.RetentionPolicy }{Body: api.RetentionPolicy{
		VersionGrouping:  string(spi.RetentionGrouping(s.kernel.Formats(), repo)),
		ID:               p.ID.String(),
		RepoID:           p.RepoID.String(),
		Enabled:          p.Enabled,
		MaxAgeDays:       p.MaxAgeDays,
		KeepLastVersions: p.KeepLastVersions,
		PathPrefix:       p.PathPrefix,
		IncludeRegex:     p.IncludeRegex,
		ExcludeRegex:     p.ExcludeRegex,
		MinSizeBytes:     p.MinSizeBytes,
		LastRunAt:        p.LastRunAt,
		CreatedAt:        p.CreatedAt,
		UpdatedAt:        p.UpdatedAt,
	}}, nil
}

func mapOIDCProvider(p domain.OIDCProvider) api.OIDCProvider {
	scopes := p.Scopes
	if scopes == nil {
		scopes = []string{}
	}
	groups := p.AdminGroups
	if groups == nil {
		groups = []string{}
	}
	return api.OIDCProvider{
		ID:              p.ID.String(),
		Name:            p.Name,
		IssuerURL:       publicConfigURL(p.IssuerURL),
		ClientID:        p.ClientID,
		HasClientSecret: p.ClientSecret != "",
		RedirectURL:     publicConfigURL(p.RedirectURL),
		Scopes:          scopes,
		DefaultRole:     string(p.DefaultRole),
		AdminGroups:     groups,
		Enabled:         p.Enabled,
		CreatedAt:       p.CreatedAt,
		UpdatedAt:       p.UpdatedAt,
	}
}
