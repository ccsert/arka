package httpapi

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

func (s *Server) registerIdentityRoutes() {
	s.registerGrantBatch()
	s.registerUserAccess()
	s.registerAccessReview()
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "login",
		Method:      http.MethodPost,
		Path:        "/api/v1/auth/login",
		Summary:     "Authenticate with username and password",
		Tags:        []string{"Auth"},
	}, func(ctx context.Context, input *struct{ Body api.LoginRequest }) (*struct{ Body api.LoginResponse }, error) {
		u, tok, exp, err := s.kernel.Auth().Login(ctx, input.Body.Username, input.Body.Password)
		if err != nil {
			attempted := input.Body.Username
			if attempted == "" {
				attempted = "unknown"
			}
			reason := "invalid credentials"
			if de, ok := domain.AsError(err); ok {
				reason = de.Message
			}
			clientIP := auth.ClientIPFrom(ctx)
			if s.allowDeniedAudit(clientIP, "/api/v1/auth/login") {
				s.recordAudit(ctx, attempted, "auth.login.failed", "auth", attempted, "denied", authLoginAuditDetail{
					ResourceName: attempted,
					Username:     attempted,
					Reason:       reason,
					ClientIP:     clientIP,
				})
			}
			return nil, toAPIError(ctx, err)
		}
		s.recordAudit(ctx, u.Username, "auth.login", "user", u.ID.String(), "success", authLoginAuditDetail{
			ResourceName: u.Username,
			Username:     u.Username,
			Role:         string(u.Role),
			ClientIP:     auth.ClientIPFrom(ctx),
			AuthMethod:   "password",
		})
		return &struct{ Body api.LoginResponse }{
			Body: api.LoginResponse{
				Token:     tok,
				ExpiresAt: exp,
				User:      mapUser(u),
			},
		}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "getCurrentPrincipal",
		Method:      http.MethodGet,
		Path:        "/api/v1/auth/me",
		Summary:     "Return current authenticated principal",
		Tags:        []string{"Auth"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body api.CurrentPrincipal }, error) {
		p := auth.PrincipalFrom(ctx)
		caps, err := s.kernel.Capabilities(ctx, p)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		if !auth.APITokenAllows(p, domain.PermAdmin) {
			caps = slices.DeleteFunc(slices.Clone(caps), func(capability string) bool {
				return !auth.APITokenAllowsCapability(p, capability)
			})
		}
		uid := ""
		if !p.UserID.IsZero() {
			uid = p.UserID.String()
		}
		return &struct{ Body api.CurrentPrincipal }{
			Body: api.CurrentPrincipal{Capabilities: caps,
				Authenticated: p.Authenticated,
				UserID:        uid,
				Username:      p.Username,
				Role:          string(p.Role),
				AuthMethod:    p.AuthMethod,
				Teams:         append([]string{}, p.Teams...),
			},
		}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "listUsers",
		Method:      http.MethodGet,
		Path:        "/api/v1/users",
		Summary:     "List all users (admin only)",
		Tags:        []string{"Identity"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body api.UserList }, error) {
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		users, err := s.kernel.Store().ListUsers(ctx)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		items := make([]api.User, 0, len(users))
		for _, u := range users {
			items = append(items, mapUser(u))
		}
		return &struct{ Body api.UserList }{Body: api.UserList{Items: items, Total: len(items)}}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID:   "createUser",
		Method:        http.MethodPost,
		Path:          "/api/v1/users",
		Summary:       "Create a local user (admin only)",
		DefaultStatus: http.StatusCreated,
		Tags:          []string{"Identity"},
	}, func(ctx context.Context, input *struct{ Body api.CreateUserRequest }) (*struct{ Body api.User }, error) {
		p := auth.PrincipalFrom(ctx)
		if err := auth.RequireAdmin(p); err != nil {
			return nil, toAPIError(ctx, err)
		}
		if p.APITokenPermission != "" {
			return nil, toAPIError(ctx, domain.Forbidden("scoped API tokens cannot create local users"))
		}
		hash, err := auth.HashPassword(input.Body.Password)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		u, err := s.kernel.Store().CreateUser(ctx, domain.User{
			ID:           domain.NewUserID(),
			Username:     input.Body.Username,
			DisplayName:  input.Body.DisplayName,
			Email:        input.Body.Email,
			Role:         domain.Role(input.Body.Role),
			PasswordHash: hash,
		})
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		s.recordPrincipalAudit(ctx, "user.create", "user", u.ID.String(), "success", userAuditDetail{
			ResourceName: u.Username,
			Role:         string(u.Role),
			Email:        u.Email,
			ClientIP:     auth.ClientIPFrom(ctx),
			AuthMethod:   p.AuthMethod,
		})
		return &struct{ Body api.User }{Body: mapUser(u)}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "updateUser",
		Method:      http.MethodPatch,
		Path:        "/api/v1/users/{id}",
		Summary:     "Update a user's profile, role, disabled state, or local password (admin only)",
		Tags:        []string{"Identity"},
	}, func(ctx context.Context, input *struct {
		ID   string `path:"id" format:"uuid"`
		Body api.UpdateUserRequest
	}) (*struct{ Body api.User }, error) {
		p := auth.PrincipalFrom(ctx)
		if err := auth.RequireAdmin(p); err != nil {
			return nil, toAPIError(ctx, err)
		}
		if input.Body.Password != nil && p.APITokenPermission != "" {
			return nil, toAPIError(ctx, domain.Forbidden("scoped API tokens cannot set user passwords"))
		}
		id, err := domain.ParseUserID(input.ID)
		if err != nil || id.IsZero() {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid user id"))
		}
		u, err := s.kernel.Store().GetUser(ctx, id)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		prevRole := string(u.Role)
		prevDisabled := u.Disabled
		if input.Body.DisplayName != nil {
			u.DisplayName = *input.Body.DisplayName
		}
		if input.Body.Email != nil {
			u.Email = *input.Body.Email
		}
		if input.Body.Role != nil {
			if id == p.UserID && domain.Role(*input.Body.Role) != domain.RoleAdmin {
				return nil, toAPIError(ctx, domain.InvalidInput("cannot demote your own admin account"))
			}
			u.Role = domain.Role(*input.Body.Role)
		}
		if input.Body.Disabled != nil {
			if id == p.UserID && *input.Body.Disabled {
				return nil, toAPIError(ctx, domain.InvalidInput("cannot disable your own account"))
			}
			u.Disabled = *input.Body.Disabled
		}
		if input.Body.Password != nil {
			if auth.IsFederatedPasswordHash(u.PasswordHash) {
				return nil, toAPIError(ctx, domain.InvalidState("federated accounts do not have local passwords"))
			}
			hash, err := auth.HashPassword(*input.Body.Password)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			u.PasswordHash = hash
		}
		updated, err := s.kernel.Store().UpdateUser(ctx, u)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		disabled := updated.Disabled
		s.recordPrincipalAudit(ctx, "user.update", "user", updated.ID.String(), "success", userAuditDetail{
			ResourceName:    updated.Username,
			PreviousRole:    prevRole,
			Role:            string(updated.Role),
			Email:           updated.Email,
			Disabled:        &disabled,
			DisabledChanged: prevDisabled != updated.Disabled,
			PasswordReset:   input.Body.Password != nil,
			ClientIP:        auth.ClientIPFrom(ctx),
			AuthMethod:      p.AuthMethod,
		})
		return &struct{ Body api.User }{Body: mapUser(updated)}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID:   "changeMyPassword",
		Method:        http.MethodPut,
		Path:          "/api/v1/auth/password",
		Summary:       "Change the authenticated local user's password",
		DefaultStatus: http.StatusNoContent,
		Tags:          []string{"Auth"},
	}, func(ctx context.Context, input *struct{ Body api.ChangePasswordRequest }) (*struct{}, error) {
		p := auth.PrincipalFrom(ctx)
		if !p.Authenticated || p.UserID.IsZero() {
			return nil, toAPIError(ctx, domain.Unauthorized("authentication required"))
		}
		u, err := s.kernel.Store().GetUser(ctx, p.UserID)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		if auth.IsFederatedPasswordHash(u.PasswordHash) {
			return nil, toAPIError(ctx, domain.InvalidState("federated accounts cannot change local password"))
		}
		if !auth.VerifyPassword(u.PasswordHash, input.Body.CurrentPassword) {
			s.recordPrincipalAudit(ctx, "auth.password.change", "user", u.ID.String(), "denied", userAuditDetail{
				ResourceName: u.Username,
				ClientIP:     auth.ClientIPFrom(ctx),
				AuthMethod:   p.AuthMethod,
			})
			return nil, toAPIError(ctx, domain.Unauthorized("current password is incorrect"))
		}
		hash, err := auth.HashPassword(input.Body.NewPassword)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		u.PasswordHash = hash
		if _, err := s.kernel.Store().UpdateUser(ctx, u); err != nil {
			return nil, toAPIError(ctx, err)
		}
		s.recordPrincipalAudit(ctx, "auth.password.change", "user", u.ID.String(), "success", userAuditDetail{
			ResourceName: u.Username,
			ClientIP:     auth.ClientIPFrom(ctx),
			AuthMethod:   p.AuthMethod,
		})
		return &struct{}{}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "listMyTokens",
		Method:      http.MethodGet,
		Path:        "/api/v1/tokens",
		Summary:     "List API tokens for the current user",
		Tags:        []string{"Identity"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body api.APITokenList }, error) {
		p := auth.PrincipalFrom(ctx)
		if !p.Authenticated {
			return nil, toAPIError(ctx, domain.Unauthorized("authentication required"))
		}
		tokens, err := s.kernel.Store().ListUserAPITokens(ctx, p.UserID)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		items := make([]api.APIToken, 0, len(tokens))
		for _, t := range tokens {
			items = append(items, mapToken(t))
		}
		return &struct{ Body api.APITokenList }{Body: api.APITokenList{Items: items, Total: len(items)}}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID:   "createMyToken",
		Method:        http.MethodPost,
		Path:          "/api/v1/tokens",
		Summary:       "Create a new API token for CI/CD or CLI usage",
		DefaultStatus: http.StatusCreated,
		Tags:          []string{"Identity"},
	}, func(ctx context.Context, input *struct{ Body api.CreateAPITokenRequest }) (*struct{ Body api.CreateAPITokenResponse }, error) {
		p := auth.PrincipalFrom(ctx)
		if !p.Authenticated {
			return nil, toAPIError(ctx, domain.Unauthorized("authentication required"))
		}
		if _, err := auth.ParseAPITokenScopes(input.Body.Scopes); err != nil {
			return nil, toAPIError(ctx, err)
		}
		plain, prefix, hash, err := auth.GenerateAPIToken()
		if err != nil {
			return nil, toAPIError(ctx, domain.Internal("generate api token", err))
		}
		var exp *time.Time
		if input.Body.ExpiresInDays > 0 {
			t := time.Now().UTC().AddDate(0, 0, input.Body.ExpiresInDays)
			exp = &t
		}
		tok, err := s.kernel.Store().CreateAPIToken(ctx, domain.APIToken{
			ID:          domain.NewTokenID(),
			UserID:      p.UserID,
			Name:        input.Body.Name,
			TokenPrefix: prefix,
			TokenHash:   hash,
			Scopes:      input.Body.Scopes,
			ExpiresAt:   exp,
		})
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		expStr := ""
		if tok.ExpiresAt != nil {
			expStr = tok.ExpiresAt.UTC().Format(time.RFC3339)
		}
		s.recordPrincipalAudit(ctx, "token.create", "api_token", tok.ID.String(), "success", tokenAuditDetail{
			ResourceName: tok.Name,
			Prefix:       tok.TokenPrefix,
			ExpiresAt:    expStr,
			ClientIP:     auth.ClientIPFrom(ctx),
			AuthMethod:   p.AuthMethod,
		})
		return &struct{ Body api.CreateAPITokenResponse }{
			Body: api.CreateAPITokenResponse{
				Token:     mapToken(tok),
				Plaintext: plain,
			},
		}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID:   "revokeToken",
		Method:        http.MethodDelete,
		Path:          "/api/v1/tokens/{id}",
		Summary:       "Revoke an API token",
		DefaultStatus: http.StatusNoContent,
		Tags:          []string{"Identity"},
	}, func(ctx context.Context, input *struct {
		ID string `path:"id" format:"uuid"`
	}) (*struct{}, error) {
		p := auth.PrincipalFrom(ctx)
		if !p.Authenticated {
			return nil, toAPIError(ctx, domain.Unauthorized("authentication required"))
		}
		id, err := domain.ParseTokenID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid token id"))
		}
		if err := s.kernel.Store().RevokeAPIToken(ctx, id); err != nil {
			return nil, toAPIError(ctx, err)
		}
		s.recordPrincipalAudit(ctx, "token.revoke", "api_token", id.String(), "success", tokenAuditDetail{
			ClientIP:   auth.ClientIPFrom(ctx),
			AuthMethod: p.AuthMethod,
		})
		return &struct{}{}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "listRepositoryGrants",
		Method:      http.MethodGet,
		Path:        "/api/v1/repositories/{id}/grants",
		Summary:     "List RBAC grants on a repository",
		Tags:        []string{"Identity"},
	}, func(ctx context.Context, input *struct {
		ID string `path:"id" format:"uuid"`
	}) (*struct{ Body api.GrantList }, error) {
		id, err := domain.ParseRepoID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid repository id"))
		}
		if err := s.kernel.RequireRepositoryAdmin(ctx, auth.PrincipalFrom(ctx), id); err != nil {
			return nil, toAPIError(ctx, err)
		}
		grants, err := s.kernel.Store().ListGrantsByRepo(ctx, id)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		items := make([]api.Grant, 0, len(grants))
		for _, g := range grants {
			items = append(items, mapGrant(g))
		}
		return &struct{ Body api.GrantList }{Body: api.GrantList{Items: items, Total: len(items)}}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "upsertRepositoryGrant",
		Method:      http.MethodPut,
		Path:        "/api/v1/repositories/{id}/grants",
		Summary:     "Grant or update a user or team permission on a repository",
		Tags:        []string{"Identity"},
	}, func(ctx context.Context, input *struct {
		ID   string `path:"id" format:"uuid"`
		Body api.UpsertGrantRequest
	}) (*struct{ Body api.Grant }, error) {
		repoID, err := domain.ParseRepoID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid repository id"))
		}
		grant, err := parseGrantInput(repoID, input.Body)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		g, err := s.kernel.UpsertRepositoryGrant(ctx, auth.PrincipalFrom(ctx), grant)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		return &struct{ Body api.Grant }{Body: mapGrant(g)}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID:   "deleteRepositoryGrant",
		Method:        http.MethodDelete,
		Path:          "/api/v1/repositories/{id}/grants/{grantId}",
		Summary:       "Remove a repository grant",
		DefaultStatus: http.StatusNoContent,
		Tags:          []string{"Identity"},
	}, func(ctx context.Context, input *struct {
		ID      string `path:"id" format:"uuid"`
		GrantID string `path:"grantId" format:"uuid"`
	}) (*struct{}, error) {
		repoID, err := domain.ParseRepoID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid repository id"))
		}
		gid, err := domain.ParseGrantID(input.GrantID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid grant id"))
		}
		if err := s.kernel.DeleteRepositoryGrant(ctx, auth.PrincipalFrom(ctx), repoID, gid); err != nil {
			return nil, toAPIError(ctx, err)
		}
		return &struct{}{}, nil
	})
}

func mapUser(u domain.User) api.User {
	return api.User{
		ID:          u.ID.String(),
		Username:    u.Username,
		DisplayName: u.DisplayName,
		Email:       u.Email,
		Role:        string(u.Role),
		Disabled:    u.Disabled,
		CreatedAt:   u.CreatedAt,
	}
}

func mapToken(t domain.APIToken) api.APIToken {
	scopes := t.Scopes
	if scopes == nil {
		scopes = []string{}
	}
	return api.APIToken{
		ID:          t.ID.String(),
		UserID:      t.UserID.String(),
		Name:        t.Name,
		TokenPrefix: t.TokenPrefix,
		Scopes:      scopes,
		ExpiresAt:   t.ExpiresAt,
		LastUsedAt:  t.LastUsedAt,
		RevokedAt:   t.RevokedAt,
		CreatedAt:   t.CreatedAt,
	}
}

func parseGrantInput(repo domain.RepoID, input api.UpsertGrantRequest) (domain.Grant, error) {
	if (input.UserID == "") == (input.TeamID == "") {
		return domain.Grant{}, domain.InvalidInput("exactly one of userId or teamId is required")
	}
	prefix, err := auth.NormalizePathPrefix(input.PathPrefix)
	if err != nil {
		return domain.Grant{}, err
	}
	g := domain.Grant{RepoID: repo, Permission: domain.Permission(input.Permission), PathPrefix: prefix}
	if input.SelectorID != "" {
		id, err := parseSecurityID(input.SelectorID, domain.ParseSelectorID)
		if err != nil {
			return domain.Grant{}, err
		}
		g.SelectorID = &id
	}
	if input.UserID != "" {
		id, err := domain.ParseUserID(input.UserID)
		if err != nil || id.IsZero() {
			return domain.Grant{}, domain.InvalidInput("invalid user id")
		}
		g.UserID = &id
	} else {
		id, err := domain.ParseTeamID(input.TeamID)
		if err != nil || id.IsZero() {
			return domain.Grant{}, domain.InvalidInput("invalid team id")
		}
		g.TeamID = &id
	}
	return g, nil
}

func mapGrant(g domain.Grant) api.Grant {
	out := api.Grant{ID: g.ID.String(), RepoID: g.RepoID.String(), Permission: string(g.Permission), PathPrefix: g.PathPrefix, CreatedAt: g.CreatedAt}
	if g.SelectorID != nil {
		out.SelectorID = g.SelectorID.String()
	}
	if g.UserID != nil {
		out.UserID = g.UserID.String()
	}
	if g.TeamID != nil {
		out.TeamID = g.TeamID.String()
	}
	return out
}
