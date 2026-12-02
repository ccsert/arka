package auth

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type workloadAuthStore struct {
	spi.IdentityStore
	spi.WorkloadOIDCStore
	user     domain.User
	provider domain.WorkloadOIDCProvider
	token    domain.APIToken
	audit    domain.AuditEvent
}

func (s *workloadAuthStore) GetUser(_ context.Context, id domain.UserID) (domain.User, error) {
	if id != s.user.ID {
		return domain.User{}, domain.NotFound("missing user")
	}
	return s.user, nil
}

func (s *workloadAuthStore) GetWorkloadOIDCProviderByName(_ context.Context, name string) (domain.WorkloadOIDCProvider, error) {
	if name != s.provider.Name {
		return domain.WorkloadOIDCProvider{}, domain.NotFound("missing provider")
	}
	return s.provider, nil
}

func (s *workloadAuthStore) IssueWorkloadOIDCToken(_ context.Context, _ domain.WorkloadOIDCProvider, token domain.APIToken, audit domain.AuditEvent) error {
	s.token, s.audit = token, audit
	return nil
}

func TestWorkloadOIDCExchange(t *testing.T) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, edKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	issuer := httptest.NewServer(mux)
	defer issuer.Close()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": issuer.URL, "jwks_uri": issuer.URL + "/rsa"})
	})
	for path, key := range map[string]crypto.Signer{"/rsa": rsaKey, "/ec": ecKey, "/ed": edKey} {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(testKeySet(key, "test"))
		})
	}
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/rsa", http.StatusTemporaryRedirect)
	})

	store := &workloadAuthStore{user: domain.User{ID: domain.NewUserID(), Username: "ci"}}
	svc := NewOIDCService(nil, nil, store, issuer.Client())
	policy := domain.WorkloadOIDCProvider{
		ID: domain.NewWorkloadOIDCProviderID(), Name: "ci", IssuerURL: issuer.URL, Audience: "arka-ci",
		PrincipalUserID: store.user.ID, SubjectPattern: "subject", Scopes: []string{"read"}, MaxTTLSeconds: 900, Enabled: true,
	}
	for _, tc := range []struct {
		name, alg, jwks, subject, pattern string
		key                               crypto.Signer
		claims                            map[string]any
		assertions                        map[string]string
	}{
		{"GitHub Actions", "RS256", "", "repo:acme/app:ref:refs/heads/main", "repo:acme/app:ref:refs/heads/*", rsaKey,
			map[string]any{"repository": "acme/app", "ref": "refs/heads/main", "job_workflow_ref": "acme/ci/.github/workflows/release.yml@refs/heads/main"},
			map[string]string{"repository": "acme/app", "ref": "refs/heads/main", "job_workflow_ref": "acme/ci/.github/workflows/*@refs/heads/main"}},
		{"GitLab CI", "RS256", "", "project_path:acme/app:ref_type:branch:ref:main", "project_path:acme/app:ref_type:branch:ref:main", rsaKey,
			map[string]any{"project_path": "acme/app", "ref": "main"}, map[string]string{"project_path": "acme/app", "ref": "main"}},
		{"Kubernetes", "ES256", "/ec", "system:serviceaccount:deploy:publisher", "system:serviceaccount:deploy:*", ecKey,
			map[string]any{"aud": []string{"another", "arka-ci"}, "kubernetes.io": map[string]any{
				"namespace": "deploy", "serviceaccount": map[string]string{"name": "publisher"},
			}}, map[string]string{"/kubernetes.io/namespace": "deploy", "/kubernetes.io/serviceaccount/name": "publisher"}},
		{"EdDSA", "EdDSA", "/ed", "ci", "ci", edKey, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store.provider = policy
			if tc.jwks != "" {
				store.provider.JWKSURL = issuer.URL + tc.jwks
			}
			store.provider.SubjectPattern, store.provider.ClaimMatches = tc.pattern, tc.assertions
			claims := validTestClaims(issuer.URL, policy.Audience, "")
			claims["sub"], claims["jti"] = tc.subject, "build-id"
			for k, v := range tc.claims {
				claims[k] = v
			}
			jwt := signedIDToken(t, tc.key, tc.alg, "test", claims)
			ttl := 1
			before := time.Now()
			got, err := svc.ExchangeWorkloadToken(t.Context(), store, WorkloadOIDCExchange{Provider: policy.Name, JWT: jwt, TTLSeconds: &ttl})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(got.Token, "arkat_") || got.Username != store.user.Username || got.Provider != policy.Name ||
				!slices.Equal(got.Scopes, policy.Scopes) || got.ExpiresAt.Before(before.Add(59*time.Second)) ||
				got.ExpiresAt.After(time.Now().Add(time.Minute)) || store.token.TokenHash != HashAPIToken(got.Token) ||
				!got.ExpiresAt.Equal(*store.token.ExpiresAt) {
				t.Fatal("issued token did not match provider and lifetime policy")
			}
			var audit workloadExchangeAudit
			if err := json.Unmarshal(store.audit.Detail, &audit); err != nil {
				t.Fatal(err)
			}
			if store.audit.Action != domain.WorkloadOIDCExchangeAction || audit.Subject != tc.subject || audit.JWTID != "build-id" ||
				strings.Contains(string(store.audit.Detail), jwt) || strings.Contains(string(store.audit.Detail), got.Token) {
				t.Fatal("unexpected audit details")
			}
		})
	}

	for _, tc := range []struct {
		name, claim string
		value       any
		scopes      []string
		code        domain.ErrorCode
	}{
		{name: "expired", claim: "exp", value: time.Now().Add(-2 * time.Minute).Unix()},
		{name: "future issued at", claim: "iat", value: time.Now().Add(2 * time.Minute).Unix()},
		{name: "future not before", claim: "nbf", value: time.Now().Add(2 * time.Minute).Unix()},
		{name: "wrong issuer", claim: "iss", value: issuer.URL + "/other"},
		{name: "wrong audience", claim: "aud", value: "other"},
		{name: "wrong subject", claim: "sub", value: "other"},
		{name: "wrong claim", claim: "repository", value: "other"},
		{name: "missing claim", claim: "repository"},
		{name: "wrong claim type", claim: "repository", value: []string{"acme/app"}},
		{name: "no write grant", scopes: []string{"write"}, code: domain.ErrCodeForbidden},
		{name: "admin forbidden", scopes: []string{"admin"}, code: domain.ErrCodeInvalidInput},
		{name: "empty scopes forbidden", scopes: []string{}, code: domain.ErrCodeInvalidInput},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store.provider = policy
			store.provider.SubjectPattern = "subject"
			store.provider.ClaimMatches = map[string]string{"repository": "acme/app"}
			claims := validTestClaims(issuer.URL, policy.Audience, "")
			claims["repository"] = "acme/app"
			claims["iat"] = time.Now().Add(-10 * time.Minute).Unix()
			if tc.claim != "" {
				claims[tc.claim] = tc.value
				if tc.value == nil {
					delete(claims, tc.claim)
				}
			}
			store.token = domain.APIToken{}
			jwt := signedIDToken(t, rsaKey, "RS256", "test", claims)
			_, err := svc.ExchangeWorkloadToken(t.Context(), store, WorkloadOIDCExchange{Provider: policy.Name, JWT: jwt, Scopes: tc.scopes})
			code := tc.code
			if code == "" {
				code = domain.ErrCodeUnauthorized
			}
			if !domain.IsCode(err, code) || !store.token.ID.IsZero() {
				t.Fatalf("expected exchange to fail with %s, got %v", code, err)
			}
		})
	}
	store.provider = policy
	store.provider.JWKSURL = issuer.URL + "/redirect"
	claims := validTestClaims(issuer.URL, policy.Audience, "")
	jwt := signedIDToken(t, rsaKey, "RS256", "test", claims)
	_, err = svc.ExchangeWorkloadToken(t.Context(), store, WorkloadOIDCExchange{Provider: policy.Name, JWT: jwt})
	if !domain.IsCode(err, domain.ErrCodeUpstreamError) {
		t.Fatalf("JWKS redirect should be rejected: %v", err)
	}
	store.provider = policy
	jwt = signedIDToken(t, rsaKey, "PS256", "test", claims)
	_, err = svc.ExchangeWorkloadToken(t.Context(), store, WorkloadOIDCExchange{Provider: policy.Name, JWT: jwt})
	if !domain.IsCode(err, domain.ErrCodeUnauthorized) {
		t.Fatalf("workload exchange unexpectedly accepted PS256: %v", err)
	}
}

func TestWorkloadOIDCPolicyRequiresConcreteConstraint(t *testing.T) {
	for _, tc := range []struct {
		name, sub string
		claims    map[string]string
		valid     bool
	}{
		{name: "omitted"},
		{name: "issuer only", claims: map[string]string{"iss": "https://token.actions.githubusercontent.com"}},
		{name: "audience only", claims: map[string]string{"aud": "arka"}},
		{name: "envelope JSON pointer", claims: map[string]string{"/iss": "https://token.actions.githubusercontent.com"}},
		{name: "envelope claims only", sub: "**", claims: map[string]string{
			"exp": "2000000000", "/nbf": "1900000000", "iat": "1900000000", "jti": "run-42",
		}},
		{name: "envelope plus identity claim", claims: map[string]string{"iss": "https://token.actions.githubusercontent.com", "repository": "org/project"}, valid: true},
		{name: "subject wildcard", sub: "*"},
		{name: "only whitespace and wildcards", sub: " * ? **  ", claims: map[string]string{"ref": "**", "repository": " "}},
		{name: "only empty claim", claims: map[string]string{"ref": ""}},
		{name: "concrete subject", sub: "repo:org/project:*", valid: true},
		{name: "concrete claim", sub: "*", claims: map[string]string{"repository": "org/project"}, valid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := domain.WorkloadOIDCProvider{Name: "ci", IssuerURL: "https://issuer.example",
				Audience: "arka", PrincipalUserID: domain.NewUserID(), MaxTTLSeconds: 900,
				Scopes: []string{"read"}, SubjectPattern: tc.sub, ClaimMatches: tc.claims}
			err := ValidateWorkloadOIDCProvider(p)
			if tc.valid && err != nil || !tc.valid && !domain.IsCode(err, domain.ErrCodeInvalidInput) {
				t.Fatalf("valid=%v, got %v", tc.valid, err)
			}
		})
	}
}
