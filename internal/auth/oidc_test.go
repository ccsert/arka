package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type memOIDCStore struct {
	mu        sync.RWMutex
	providers map[string]domain.OIDCProvider
	used      map[[32]byte]bool
}

func newMemOIDCStore() *memOIDCStore {
	return &memOIDCStore{providers: make(map[string]domain.OIDCProvider), used: make(map[[32]byte]bool)}
}

func (m *memOIDCStore) ConsumeOIDCNonce(_ context.Context, digest [32]byte, expires time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.used[digest] || !time.Now().Before(expires) {
		return false, nil
	}
	m.used[digest] = true
	return true, nil
}

func (m *memOIDCStore) UpsertOIDCProvider(_ context.Context, p domain.OIDCProvider) (domain.OIDCProvider, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p.ID.IsZero() {
		p.ID = domain.NewOIDCProviderID()
	}
	m.providers[p.Name] = p
	return p, nil
}

func (m *memOIDCStore) GetOIDCProvider(_ context.Context, id domain.OIDCProviderID) (domain.OIDCProvider, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, p := range m.providers {
		if p.ID == id {
			return p, nil
		}
	}
	return domain.OIDCProvider{}, domain.NotFound("oidc provider not found")
}

func (m *memOIDCStore) GetOIDCProviderByName(_ context.Context, name string) (domain.OIDCProvider, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.providers[name]
	if !ok {
		return domain.OIDCProvider{}, domain.NotFound("oidc provider not found")
	}
	return p, nil
}

func (m *memOIDCStore) ListOIDCProviders(_ context.Context) ([]domain.OIDCProvider, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []domain.OIDCProvider
	for _, p := range m.providers {
		out = append(out, p)
	}
	return out, nil
}

func (m *memOIDCStore) DeleteOIDCProvider(_ context.Context, id domain.OIDCProviderID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for name, p := range m.providers {
		if p.ID == id {
			delete(m.providers, name)
			return nil
		}
	}
	return domain.NotFound("oidc provider not found")
}

type memIdentityStore struct {
	spi.IdentityStore
	mu     sync.RWMutex
	byName map[string]domain.User
}

func newMemIdentityStore() *memIdentityStore {
	return &memIdentityStore{byName: make(map[string]domain.User)}
}

func (m *memIdentityStore) CreateUser(_ context.Context, u domain.User) (domain.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.byName[u.Username]; exists {
		return domain.User{}, domain.Conflict("username already exists")
	}
	if u.ID.IsZero() {
		u.ID = domain.NewUserID()
	}
	m.byName[u.Username] = u
	return u, nil
}

func (m *memIdentityStore) GetUserByUsername(_ context.Context, username string) (domain.User, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	u, ok := m.byName[username]
	if !ok {
		return domain.User{}, domain.NotFound("user not found")
	}
	return u, nil
}

func TestOIDCFullFlowPKCEAndAdminGroupMapping(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var expectedChallenge string
	var expectedNonce string
	var currentGroups []string
	var currentUsername string

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(oidcDiscoveryDoc{
				Issuer:                srv.URL,
				JWKSURI:               srv.URL + "/jwks",
				AuthorizationEndpoint: srv.URL + "/authorize",
				TokenEndpoint:         srv.URL + "/token",
				UserInfoEndpoint:      srv.URL + "/userinfo",
			})
		case "/jwks":
			_ = json.NewEncoder(w).Encode(testKeySet(key, "k1"))
		case "/token":
			if err := r.ParseForm(); err != nil {
				http.Error(w, "bad form", http.StatusBadRequest)
				return
			}
			verifier := r.FormValue("code_verifier")
			if verifier == "" {
				http.Error(w, `{"error":"invalid_request","error_description":"missing code_verifier"}`, http.StatusBadRequest)
				return
			}
			mu.Lock()
			wantChallenge := expectedChallenge
			nonce := expectedNonce
			uname := currentUsername
			mu.Unlock()

			if pkceS256Challenge(verifier) != wantChallenge {
				http.Error(w, `{"error":"invalid_grant","error_description":"pkce mismatch"}`, http.StatusBadRequest)
				return
			}
			if r.FormValue("client_id") != "arka-web" || r.FormValue("client_secret") != "client-sec" {
				http.Error(w, `{"error":"invalid_client"}`, http.StatusUnauthorized)
				return
			}

			claims := validTestClaims(srv.URL, "arka-web", nonce)
			claims["sub"] = "sub-" + uname
			idTok := signedIDToken(t, key, "RS256", "k1", claims)
			_ = json.NewEncoder(w).Encode(oidcTokenResponse{
				AccessToken: "at-" + uname,
				TokenType:   "Bearer",
				IDToken:     idTok,
			})
		case "/userinfo":
			if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer at-") {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			mu.Lock()
			uname := currentUsername
			groups := append([]string(nil), currentGroups...)
			mu.Unlock()

			_ = json.NewEncoder(w).Encode(oidcClaims{
				Subject:           "sub-" + uname,
				PreferredUsername: uname,
				Name:              strings.ToUpper(uname),
				Email:             uname + "@example.com",
				Groups:            groups,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	idStore := newMemIdentityStore()
	oidcStore := newMemOIDCStore()
	ctx := context.Background()

	_, _ = oidcStore.UpsertOIDCProvider(ctx, domain.OIDCProvider{
		Name:         "corp-sso",
		IssuerURL:    srv.URL,
		ClientID:     "arka-web",
		ClientSecret: "client-sec",
		RedirectURL:  "https://arka.local/api/v1/auth/oidc/corp-sso/callback",
		Scopes:       []string{"openid", "profile", "email", "groups"},
		DefaultRole:  domain.RoleMember,
		AdminGroups:  []string{"platform-admins"},
		Enabled:      true,
	})

	authSvc := NewService(idStore, "oidc-test-signing-key", time.Hour)
	oidcSvc := NewOIDCService(authSvc, oidcStore, idStore, srv.Client())
	teamSync := &oidcTeamSyncRecorder{}
	oidcSvc.SetTeamStore(teamSync)
	authSvc.SetTeamStore(teamSync)

	// Case 1: Admin user via AdminGroups -> provisioned as admin + canonical arka1.* token.
	authURLStr, stateToken, err := oidcSvc.StartLogin(ctx, "corp-sso")
	if err != nil {
		t.Fatalf("start login: %v", err)
	}
	parsedAuthURL, err := url.Parse(authURLStr)
	if err != nil {
		t.Fatalf("parse auth url: %v", err)
	}
	q := parsedAuthURL.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
		t.Fatalf("expected PKCE S256 parameters, got %v", q)
	}
	if q.Get("state") != stateToken {
		t.Fatalf("state query param must equal returned stateToken")
	}

	mu.Lock()
	expectedChallenge = q.Get("code_challenge")
	expectedNonce = q.Get("nonce")
	currentUsername = "alice"
	currentGroups = []string{"developers", "platform-admins"}
	mu.Unlock()

	user, sessionTok, exp, err := oidcSvc.CompleteCallback(ctx, "corp-sso", "auth-code-123", stateToken)
	if err != nil {
		t.Fatalf("complete callback (admin): %v", err)
	}
	if user.Username != "alice" || user.Role != domain.RoleAdmin || user.Email != "alice@example.com" {
		t.Fatalf("unexpected provisioned admin user: %+v", user)
	}
	if !strings.HasPrefix(sessionTok, "arka1.") || time.Until(exp) <= 0 {
		t.Fatalf("expected valid canonical arka1.* token, got %q exp=%v", sessionTok, exp)
	}
	principal, err := authSvc.ParseSessionToken(sessionTok)
	if err != nil {
		t.Fatalf("parse minted session token: %v", err)
	}
	if teamSync.user != user.ID || teamSync.source != "oidc" || !slices.Equal(teamSync.groups, []string{"developers", "platform-admins"}) {
		t.Fatalf("OIDC sync received %+v", teamSync)
	}
	if !principal.Authenticated || principal.UserID != user.ID || principal.Role != domain.RoleAdmin || !slices.Equal(principal.Teams, []string{"engineering"}) {
		t.Fatalf("unexpected parsed principal: %+v", principal)
	}

	// Case 2: Non-admin user falls back to DefaultRole ("member").
	authURLStr2, stateToken2, err := oidcSvc.StartLogin(ctx, "corp-sso")
	if err != nil {
		t.Fatalf("start login 2: %v", err)
	}
	parsed2, _ := url.Parse(authURLStr2)
	mu.Lock()
	expectedChallenge = parsed2.Query().Get("code_challenge")
	expectedNonce = parsed2.Query().Get("nonce")
	currentUsername = "bob"
	currentGroups = []string{"developers"}
	mu.Unlock()

	bob, bobTok, _, err := oidcSvc.CompleteCallback(ctx, "corp-sso", "auth-code-456", stateToken2)
	if err != nil {
		t.Fatalf("complete callback (member): %v", err)
	}
	if bob.Username != "bob" || bob.Role != domain.RoleMember {
		t.Fatalf("expected member role for bob, got %+v", bob)
	}
	bobPrincipal, err := authSvc.ParseSessionToken(bobTok)
	if err != nil || bobPrincipal.Role != domain.RoleMember {
		t.Fatalf("unexpected bob principal: %+v err=%v", bobPrincipal, err)
	}

	// Case 3: Subsequent login reuses existing user ID cleanly.
	authURLStr3, stateToken3, err := oidcSvc.StartLogin(ctx, "corp-sso")
	if err != nil {
		t.Fatalf("start login 3: %v", err)
	}
	parsed3, _ := url.Parse(authURLStr3)
	mu.Lock()
	expectedChallenge = parsed3.Query().Get("code_challenge")
	expectedNonce = parsed3.Query().Get("nonce")
	currentUsername = "bob"
	currentGroups = []string{"developers"}
	mu.Unlock()

	bobAgain, _, _, err := oidcSvc.CompleteCallback(ctx, "corp-sso", "auth-code-789", stateToken3)
	if err != nil {
		t.Fatalf("complete callback (repeat): %v", err)
	}
	if bobAgain.ID != bob.ID {
		t.Fatalf("expected repeat login to reuse existing user ID %s, got %s", bob.ID, bobAgain.ID)
	}
}

func TestOIDCRejectsTamperedStateAndProviderMismatch(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/.well-known/openid-configuration" {
			_ = json.NewEncoder(w).Encode(oidcDiscoveryDoc{
				Issuer:                srv.URL,
				JWKSURI:               srv.URL + "/jwks",
				AuthorizationEndpoint: srv.URL + "/authorize",
				TokenEndpoint:         srv.URL + "/token",
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	idStore := newMemIdentityStore()
	oidcStore := newMemOIDCStore()
	ctx := context.Background()

	_, _ = oidcStore.UpsertOIDCProvider(ctx, domain.OIDCProvider{
		Name:        "okta",
		IssuerURL:   srv.URL,
		ClientID:    "cid",
		RedirectURL: "https://arka.local/callback",
		DefaultRole: domain.RoleMember,
		Enabled:     true,
	})
	_, _ = oidcStore.UpsertOIDCProvider(ctx, domain.OIDCProvider{
		Name:        "disabled-idp",
		IssuerURL:   srv.URL,
		ClientID:    "cid",
		RedirectURL: "https://arka.local/callback",
		DefaultRole: domain.RoleMember,
		Enabled:     false,
	})

	authSvc := NewService(idStore, "state-test-secret", time.Hour)
	oidcSvc := NewOIDCService(authSvc, oidcStore, idStore, srv.Client())

	if _, _, err := oidcSvc.StartLogin(ctx, "disabled-idp"); !domain.IsCode(err, domain.ErrCodeInvalidState) {
		t.Fatalf("expected invalid_state for disabled provider, got %v", err)
	}

	_, stateToken, err := oidcSvc.StartLogin(ctx, "okta")
	if err != nil {
		t.Fatalf("start login: %v", err)
	}

	if _, _, _, err := oidcSvc.CompleteCallback(ctx, "okta", "code", stateToken+"tampered"); !domain.IsCode(err, domain.ErrCodeUnauthorized) {
		t.Fatalf("expected unauthorized for tampered state, got %v", err)
	}

	if _, _, _, err := oidcSvc.CompleteCallback(ctx, "other-provider", "code", stateToken); !domain.IsCode(err, domain.ErrCodeUnauthorized) {
		t.Fatalf("expected unauthorized for provider mismatch, got %v", err)
	}
}

type oidcTeamSyncRecorder struct {
	spi.TeamStore
	user   domain.UserID
	source string
	groups []string
}

func (s *oidcTeamSyncRecorder) SyncExternalTeamMemberships(_ context.Context, user domain.UserID, source string, groups []string) error {
	s.user, s.source, s.groups = user, source, slices.Clone(groups)
	return nil
}

func (s *oidcTeamSyncRecorder) ListUserTeams(context.Context, domain.UserID) ([]domain.Team, error) {
	return []domain.Team{{Name: "engineering", Role: domain.RoleMember}}, nil
}
