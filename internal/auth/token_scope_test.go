package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type tokenScopeStore struct {
	spi.IdentityStore
	token domain.APIToken
	user  domain.User
	grant domain.Grant
}

func (s *tokenScopeStore) FindActiveAPITokenByHash(context.Context, string) (domain.APIToken, domain.User, error) {
	return s.token, s.user, nil
}

func (s *tokenScopeStore) TouchAPIToken(context.Context, domain.TokenID) error { return nil }

func (s *tokenScopeStore) GetUser(context.Context, domain.UserID) (domain.User, error) {
	return s.user, nil
}

func (s *tokenScopeStore) GetUserRepoGrant(_ context.Context, _ domain.UserID, id domain.RepoID) (domain.Grant, bool, error) {
	return s.grant, s.grant.RepoID == id, nil
}

func TestAPITokenScopeIntersectsLiveAuthorization(t *testing.T) {
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "private", Online: true}
	for _, tc := range []struct {
		name          string
		scopes        []string
		role          domain.Role
		grant         domain.Permission
		repositoryMax domain.Permission
		platformAdmin bool
	}{
		{"read on admin", []string{"read"}, domain.RoleAdmin, "", domain.PermRead, false},
		{"read and write on admin", []string{"read", "write"}, domain.RoleAdmin, "", domain.PermWrite, false},
		{"admin on admin", []string{"admin"}, domain.RoleAdmin, "", domain.PermAdmin, true},
		{"admin on writer", []string{"admin"}, domain.RoleMember, domain.PermWrite, domain.PermWrite, false},
		{"admin on reader", []string{"admin"}, domain.RoleMember, domain.PermRead, domain.PermRead, false},
		{"admin without grant", []string{"admin"}, domain.RoleMember, "", "", false},
		{"write on repo admin", []string{"write"}, domain.RoleMember, domain.PermAdmin, domain.PermWrite, false},
		{"empty on admin", []string{}, domain.RoleAdmin, "", domain.PermAdmin, true},
		{"empty on writer", nil, domain.RoleMember, domain.PermWrite, domain.PermWrite, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &tokenScopeStore{
				token: domain.APIToken{Scopes: tc.scopes},
				user:  domain.User{ID: domain.NewUserID(), Role: tc.role},
				grant: domain.Grant{RepoID: repo.ID, Permission: tc.grant},
			}
			svc := NewService(store, "test-key", 0)
			req := httptest.NewRequest(http.MethodGet, "/repository/private/a.txt", nil)
			req.SetBasicAuth("ci", "arkat_test")
			ctx := context.Background()
			p, err := svc.AuthenticateRequest(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			refreshed, err := svc.RefreshPrincipal(ctx, p)
			if err != nil {
				t.Fatal(err)
			}
			for _, principal := range []domain.Principal{p, refreshed} {
				for _, perm := range []domain.Permission{domain.PermRead, domain.PermWrite, domain.PermAdmin} {
					err := svc.AuthorizeRepository(ctx, principal, repo, perm)
					if (err == nil) != permissionSatisfies(tc.repositoryMax, perm) || err != nil && !domain.IsCode(err, domain.ErrCodeForbidden) {
						t.Errorf("permission %s: %v", perm, err)
					}
				}
				if err := RequireAdmin(principal); (err == nil) != tc.platformAdmin {
					t.Errorf("platform admin check: %v", err)
				}
			}
		})
	}
}

func TestStoredAPITokenScopesAndRepositoryPublication(t *testing.T) {
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "publish", Online: true}
	other := domain.Repository{ID: domain.NewRepoID(), Name: "other", Online: true}
	store := &tokenScopeStore{
		user:  domain.User{ID: domain.NewUserID(), Role: domain.RoleMember},
		grant: domain.Grant{RepoID: repo.ID, Permission: domain.PermAdmin},
	}
	svc := NewService(store, "test-key", 0)
	ctx := context.Background()
	authenticate := func(method, path string) (domain.Principal, error) {
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer arkat_test")
		return svc.AuthenticateRequest(ctx, req)
	}

	for _, scopes := range [][]string{{"read", "unknown"}, {repo.ID.String()}, {""}, {"Read"}, {" read "}} {
		store.token.Scopes = scopes
		if _, err := authenticate(http.MethodPut, "/repository/publish/a"); !domain.IsCode(err, domain.ErrCodeUnauthorized) {
			t.Fatalf("stored scopes %q: wanted unauthorized, got %v", scopes, err)
		}
	}

	store.token = domain.APIToken{TokenPrefix: domain.RepositoryPublishTokenPrefix + "_abcd", Scopes: []string{repo.ID.String()}}
	p, err := authenticate(http.MethodPut, "/repository/publish/a")
	if err != nil || p.PublishRepoID != repo.ID || p.AuthMethod != "repository_publish" {
		t.Fatalf("publication token: principal=%+v, err=%v", p, err)
	}
	if err := svc.AuthorizeRepository(ctx, p, repo, domain.PermWrite); err != nil {
		t.Fatal(err)
	}
	if err := svc.AuthorizeRepository(ctx, p, repo, domain.PermAdmin); !domain.IsCode(err, domain.ErrCodeForbidden) {
		t.Fatalf("publication repo admin: %v", err)
	}
	if err := svc.AuthorizeRepository(ctx, p, other, domain.PermWrite); !domain.IsCode(err, domain.ErrCodeForbidden) {
		t.Fatalf("publication on another repo: %v", err)
	}
	if _, err := svc.RefreshPrincipal(ctx, p); !domain.IsCode(err, domain.ErrCodeUnauthorized) {
		t.Fatalf("publication principal refresh: %v", err)
	}
	for _, req := range []struct{ method, path string }{
		{http.MethodGet, "/repository/publish/a"},
		{http.MethodPost, "/api/v1/tokens"},
	} {
		if _, err := authenticate(req.method, req.path); !domain.IsCode(err, domain.ErrCodeUnauthorized) {
			t.Fatalf("publication %s %s: %v", req.method, req.path, err)
		}
	}
}

func TestScopedAPITokenCannotExchangeForUnscopedProtocolSession(t *testing.T) {
	store := &tokenScopeStore{
		token: domain.APIToken{Scopes: []string{"read"}},
		user:  domain.User{ID: domain.NewUserID(), Role: domain.RoleAdmin},
	}
	svc := NewService(store, "test-key", 0)
	for _, path := range []string{"/v2/token", "/repository/packages/v2/users/authenticate/"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.SetBasicAuth("ci", "arkat_test")
		if _, err := svc.AuthenticateRequest(req.Context(), req); !domain.IsCode(err, domain.ErrCodeUnauthorized) {
			t.Fatalf("%s: scoped API token exchange should fail, got %v", path, err)
		}
		store.token.Scopes = nil
		if _, err := svc.AuthenticateRequest(req.Context(), req); err != nil {
			t.Fatalf("%s: legacy API token exchange should work, got %v", path, err)
		}
		store.token.Scopes = []string{"read"}
	}
}
