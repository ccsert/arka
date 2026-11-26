package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func TestSessionTokenRoundTripAndTamperRejection(t *testing.T) {
	svc := NewService(nil, "unit-test-secret", time.Hour)
	uid := domain.NewUserID()

	tok, exp, err := svc.IssueSessionToken(domain.User{
		ID:       uid,
		Username: "alice",
		Role:     domain.RoleAdmin,
	})
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	if time.Until(exp) <= 0 {
		t.Fatalf("expected future expiry, got %v", exp)
	}

	p, err := svc.ParseSessionToken(tok)
	if err != nil {
		t.Fatalf("parse valid token: %v", err)
	}
	if !p.Authenticated || p.UserID != uid || p.Username != "alice" || p.Role != domain.RoleAdmin {
		t.Fatalf("unexpected principal: %+v", p)
	}

	if _, err := svc.ParseSessionToken(tok + "tampered"); err == nil {
		t.Fatal("expected tampered token to be rejected")
	}
}

func TestGenerateAPITokenFormatAndHash(t *testing.T) {
	plain, prefix, hash, err := GenerateAPIToken()
	if err != nil {
		t.Fatalf("generate api token: %v", err)
	}
	if len(prefix) != 8 || len(hash) != 64 {
		t.Fatalf("unexpected prefix/hash lengths: %d / %d", len(prefix), len(hash))
	}
	if HashAPIToken(plain) != hash {
		t.Fatal("HashAPIToken must deterministically match generated hash")
	}
}

type nugetTokenStore struct {
	spi.IdentityStore
	hash string
	user domain.User
}

func (s *nugetTokenStore) FindActiveAPITokenByHash(_ context.Context, hash string) (domain.APIToken, domain.User, error) {
	if hash != s.hash {
		return domain.APIToken{}, domain.User{}, domain.Unauthorized("invalid token")
	}
	return domain.APIToken{ID: domain.NewTokenID(), UserID: s.user.ID}, s.user, nil
}

func (s *nugetTokenStore) TouchAPIToken(_ context.Context, _ domain.TokenID) error { return nil }

func TestAuthenticateRequestNuGetAPIKey(t *testing.T) {
	plain, _, hash, err := GenerateAPIToken()
	if err != nil {
		t.Fatal(err)
	}
	user := domain.User{ID: domain.NewUserID(), Username: "ci-dotnet", Role: domain.RoleMember}
	svc := NewService(&nugetTokenStore{hash: hash, user: user}, "secret", time.Hour)

	req := httptest.NewRequest(http.MethodPut, "/repository/nuget-hosted/api/v2/package", nil)
	req.Header.Set("X-NuGet-ApiKey", plain)
	p, err := svc.AuthenticateRequest(context.Background(), req)
	if err != nil || !p.Authenticated || p.Username != "ci-dotnet" || p.AuthMethod != "token" {
		t.Fatalf("expected valid X-NuGet-ApiKey auth, got %+v, err=%v", p, err)
	}

	badReq := httptest.NewRequest(http.MethodPut, "/repository/nuget-hosted/api/v2/package", nil)
	badReq.Header.Set("X-NuGet-ApiKey", "not-an-arka-token")
	if _, err := svc.AuthenticateRequest(context.Background(), badReq); !domain.IsCode(err, domain.ErrCodeUnauthorized) {
		t.Fatalf("expected fail-closed unauthorized for invalid X-NuGet-ApiKey, got %v", err)
	}

	apiReq := httptest.NewRequest(http.MethodGet, "/api/v1/repositories", nil)
	apiReq.Header.Set("X-NuGet-ApiKey", plain)
	p, err = svc.AuthenticateRequest(context.Background(), apiReq)
	if err != nil || p.Authenticated {
		t.Fatalf("X-NuGet-ApiKey must only apply to /repository/* data plane, got %+v, err=%v", p, err)
	}
}

type teamPrincipalStore struct {
	spi.IdentityStore
	spi.TeamStore
	user  domain.User
	teams []domain.Team
}

func (s *teamPrincipalStore) GetUser(context.Context, domain.UserID) (domain.User, error) {
	return s.user, nil
}

func (s *teamPrincipalStore) ListUserTeams(context.Context, domain.UserID) ([]domain.Team, error) {
	return s.teams, nil
}

func TestSessionRoleUsesLiveTeamMembership(t *testing.T) {
	store := &teamPrincipalStore{
		user:  domain.User{ID: domain.NewUserID(), Username: "member", Role: domain.RoleMember},
		teams: []domain.Team{{Name: "platform", Role: domain.RoleAdmin}},
	}
	svc := NewService(store, "key", time.Hour)
	_, tok, _, err := svc.issueUserSession(context.Background(), store.user)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	p, err := svc.AuthenticateRequest(context.Background(), req)
	if err != nil || p.Role != domain.RoleAdmin || len(p.Teams) != 1 || p.Teams[0] != "platform" {
		t.Fatalf("principal=%+v, err=%v", p, err)
	}
	store.teams = nil
	p, err = svc.AuthenticateRequest(context.Background(), req)
	if err != nil || p.Role != domain.RoleMember || len(p.Teams) != 0 {
		t.Fatalf("stale permission: principal=%+v, err=%v", p, err)
	}
	store.user.Disabled = true
	if _, err := svc.AuthenticateRequest(context.Background(), req); !domain.IsCode(err, domain.ErrCodeUnauthorized) {
		t.Fatalf("disabled user: %v", err)
	}
}
