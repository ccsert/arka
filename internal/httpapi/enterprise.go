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
	s.registerWebhookRoutes()
	s.registerRetentionLibrary()
	s.registerRetentionOperations()
	s.registerRecovery()
	s.registerRetentionProtection()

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
		if input.Body.CreateOnly && input.Body.ExpectedUpdatedAt != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("createOnly and expectedUpdatedAt are mutually exclusive"))
		}
		policy := retentionInput(repoID, input.Body)
		if err := retention.ValidatePolicyPatterns(policy); err != nil {
			return nil, toAPIError(ctx, err)
		}
		repo, err := s.kernel.Store().GetRepository(ctx, repoID)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		if err := retention.ValidateRuleSupport(policy, repo, spi.RetentionGrouping(s.kernel.Formats(), repo)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		savePolicy := s.enterprise.UpsertRetentionPolicy
		if input.Body.CreateOnly {
			savePolicy = s.enterprise.CreateRetentionPolicy
		}
		pol, err := savePolicy(ctx, policy)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		return s.retentionPolicyOutput(ctx, pol)
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "runRepositoryRetention",
		Method:      http.MethodPost,
		Path:        "/api/v1/repositories/{id}/retention/run",
		Summary:     "Preview a draft or saved policy, or execute an unexpired saved plan (admin only)",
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
		actor := auth.PrincipalFrom(ctx)
		if err := auth.RequireAdmin(actor); err != nil {
			return nil, toAPIError(ctx, err)
		}
		b := input.Body
		var res domain.RetentionRunResult
		if b.DryRun {
			if b.PlanID != "" || b.Draft != nil && b.ExpectedUpdatedAt != nil {
				return nil, toAPIError(ctx, domain.InvalidInput("invalid retention preview parameters"))
			}
			var draft *domain.RetentionPolicy
			if b.Draft != nil {
				p := retentionInput(repoID, *b.Draft)
				draft = &p
			}
			res, err = s.retention.Preview(ctx, actor, repoID, draft, b.ExpectedUpdatedAt)
		} else {
			if b.Draft != nil || b.ExpectedUpdatedAt != nil {
				return nil, toAPIError(ctx, domain.InvalidInput("execution accepts a saved planId only"))
			}
			if b.PlanID == "" {
				s.recordUnconfirmedRetention(ctx, repoID, "run")
				return nil, toAPIError(ctx, domain.Conflict("preview the saved policy and supply planId"))
			}
			planID, parseErr := domain.ParseRetentionPlanID(b.PlanID)
			if parseErr != nil {
				return nil, toAPIError(ctx, domain.InvalidInput("invalid planId"))
			}
			res, err = s.retention.Execute(ctx, actor, repoID, planID)
		}
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		var confirmedID string
		if !res.PlanID.IsZero() {
			confirmedID = res.PlanID.String()
		}
		paths := res.DeletedPaths
		if paths == nil {
			paths = []string{}
		}
		var candidates []api.RetentionCandidate
		for _, c := range res.Candidates {
			candidates = append(candidates, api.RetentionCandidate(c))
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
				GuardedFiles: res.GuardedFiles, RepositoryFiles: res.RepositoryFiles, PlanID: confirmedID, ExpiresAt: res.ExpiresAt,
				CompanionCount: res.CompanionCount, Semantic: semantic,
				Candidates:     candidates,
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
		en := saved.Enabled
		s.recordPrincipalAudit(ctx, "oidc_provider.upsert", "oidc_provider", saved.ID.String(), "success", idpAuditDetail{
			ResourceName: saved.Name,
			IssuerURL:    saved.IssuerURL,
			Enabled:      &en,
			ClientIP:     auth.ClientIPFrom(ctx),
			AuthMethod:   auth.PrincipalFrom(ctx).AuthMethod,
		})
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
		s.recordPrincipalAudit(ctx, "oidc_provider.delete", "oidc_provider", id.String(), "success", idpAuditDetail{
			ClientIP:   auth.ClientIPFrom(ctx),
			AuthMethod: auth.PrincipalFrom(ctx).AuthMethod,
		})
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
			clientIP := auth.ClientIPFrom(ctx)
			if s.allowDeniedAudit(clientIP, "/api/v1/auth/oidc/callback") {
				reason := "oidc callback failed"
				if de, ok := domain.AsError(err); ok {
					reason = de.Message
				}
				s.recordAudit(ctx, "anonymous", "auth.oidc.login", "oidc_provider", input.Provider, "denied", authLoginAuditDetail{
					ResourceName: input.Provider,
					Provider:     input.Provider,
					Reason:       reason,
					ClientIP:     clientIP,
					AuthMethod:   "oidc",
				})
			}
			return nil, toAPIError(ctx, err)
		}
		s.recordAudit(ctx, u.Username, "auth.oidc.login", "user", u.ID.String(), "success", authLoginAuditDetail{
			ResourceName: u.Username,
			Username:     u.Username,
			Role:         string(u.Role),
			Provider:     input.Provider,
			ClientIP:     auth.ClientIPFrom(ctx),
			AuthMethod:   "oidc",
		})
		return &struct{ Body api.LoginResponse }{
			Body: api.LoginResponse{
				Token:     tok,
				ExpiresAt: exp,
				User:      mapUser(u),
			},
		}, nil
	})
}

func (s *Server) retentionPolicyOutput(ctx context.Context, p domain.RetentionPolicy) (*struct{ Body api.RetentionPolicy }, error) {
	repo, err := s.kernel.Store().GetRepository(ctx, p.RepoID)
	if err != nil {
		return nil, toAPIError(ctx, err)
	}
	var rules []api.RetentionRule
	for _, r := range p.Rules {
		rules = append(rules, api.RetentionRule(r))
	}
	var bindings []api.RetentionDefinition
	for _, d := range p.Bindings {
		bindings = append(bindings, definitionDTO(d))
	}
	return &struct{ Body api.RetentionPolicy }{Body: api.RetentionPolicy{
		FileProtectionSupported: retention.SupportsFileProtection(s.kernel.Formats(), repo), BuildProtection: p.BuildProtection, ProtectedPrefix: p.ProtectedPrefix,
		RecoverySupported: s.kernel.SupportsRetentionRecovery(repo),
		RecoveryDays:      p.RecoveryDays,
		Schedule:          scheduleDTO(p.Schedule),
		Bindings:          bindings,
		Rules:             rules,
		ManualOnly:        p.ManualOnly, ScheduleIntervalSeconds: int64(s.retentionInterval.Seconds()),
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

func retentionInput(repoID domain.RepoID, body api.UpsertRetentionPolicyRequest) domain.RetentionPolicy {
	var rules []domain.RetentionRule
	if body.Rules != nil {
		rules = make([]domain.RetentionRule, 0, len(*body.Rules))
		for _, r := range *body.Rules {
			rules = append(rules, domain.RetentionRule(r))
		}
	}
	return domain.RetentionPolicy{
		ExpectedUpdatedAt: body.ExpectedUpdatedAt,
		ManualOnly:        body.ManualOnly,
		Rules:             rules,
		ID:                domain.NewRetentionPolicyID(),
		RepoID:            repoID,
		Enabled:           body.Enabled,
		MaxAgeDays:        body.MaxAgeDays,
		KeepLastVersions:  body.KeepLastVersions,
		PathPrefix:        body.PathPrefix,
		IncludeRegex:      body.IncludeRegex,
		ExcludeRegex:      body.ExcludeRegex,
		MinSizeBytes:      body.MinSizeBytes,
	}
}

// Record the invocation type only. Never persist a submitted body or token.
func (s *Server) recordUnconfirmedRetention(ctx context.Context, repo domain.RepoID, operation string) {
	s.recordPrincipalAudit(ctx, "retention.run.unconfirmed", "repository", repo.String(), "denied", struct {
		Operation string `json:"operation"`
	}{operation})
}
