package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

func (s *Server) registerIdentityRoutes() {
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "login",
		Method:      http.MethodPost,
		Path:        "/api/v1/auth/login",
		Summary:     "Authenticate with username and password",
		Tags:        []string{"Auth"},
	}, func(ctx context.Context, input *struct{ Body api.LoginRequest }) (*struct{ Body api.LoginResponse }, error) {
		u, tok, exp, err := s.kernel.Auth().Login(ctx, input.Body.Username, input.Body.Password)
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

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "getCurrentPrincipal",
		Method:      http.MethodGet,
		Path:        "/api/v1/auth/me",
		Summary:     "Return current authenticated principal",
		Tags:        []string{"Auth"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body api.CurrentPrincipal }, error) {
		p := auth.PrincipalFrom(ctx)
		uid := ""
		if !p.UserID.IsZero() {
			uid = p.UserID.String()
		}
		return &struct{ Body api.CurrentPrincipal }{
			Body: api.CurrentPrincipal{
				Authenticated: p.Authenticated,
				UserID:        uid,
				Username:      p.Username,
				Role:          string(p.Role),
				AuthMethod:    p.AuthMethod,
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
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, toAPIError(ctx, err)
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
		return &struct{ Body api.User }{Body: mapUser(u)}, nil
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
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		id, err := domain.ParseRepoID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid repository id"))
		}
		grants, err := s.kernel.Store().ListGrantsByRepo(ctx, id)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		items := make([]api.Grant, 0, len(grants))
		for _, g := range grants {
			items = append(items, api.Grant{
				ID:         g.ID.String(),
				UserID:     g.UserID.String(),
				RepoID:     g.RepoID.String(),
				Permission: string(g.Permission),
				CreatedAt:  g.CreatedAt,
			})
		}
		return &struct{ Body api.GrantList }{Body: api.GrantList{Items: items, Total: len(items)}}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "upsertRepositoryGrant",
		Method:      http.MethodPut,
		Path:        "/api/v1/repositories/{id}/grants",
		Summary:     "Grant or update a user's permission on a repository",
		Tags:        []string{"Identity"},
	}, func(ctx context.Context, input *struct {
		ID   string `path:"id" format:"uuid"`
		Body api.UpsertGrantRequest
	}) (*struct{ Body api.Grant }, error) {
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		repoID, err := domain.ParseRepoID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid repository id"))
		}
		userID, err := domain.ParseUserID(input.Body.UserID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid user id"))
		}
		g, err := s.kernel.Store().UpsertGrant(ctx, domain.Grant{
			ID:         domain.NewGrantID(),
			UserID:     userID,
			RepoID:     repoID,
			Permission: domain.Permission(input.Body.Permission),
		})
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		return &struct{ Body api.Grant }{
			Body: api.Grant{
				ID:         g.ID.String(),
				UserID:     g.UserID.String(),
				RepoID:     g.RepoID.String(),
				Permission: string(g.Permission),
				CreatedAt:  g.CreatedAt,
			},
		}, nil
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
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		gid, err := domain.ParseGrantID(input.GrantID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid grant id"))
		}
		if err := s.kernel.Store().DeleteGrant(ctx, gid); err != nil {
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
