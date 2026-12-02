package e2e

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/formats/oci"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func newWorkloadTestIssuer(t *testing.T) (string, func(string, string, string) string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	mustOperations(t, err)
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	mustOperations(t, err)
	enc := base64.RawURLEncoding.EncodeToString
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": server.URL, "jwks_uri": server.URL + "/keys"})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string][]map[string]string{"keys": {{
			"kty": "RSA", "alg": "RS256", "kid": "rsa", "n": enc(key.N.Bytes()), "e": enc(big.NewInt(int64(key.E)).Bytes()),
		}, {
			"kty": "EC", "alg": "ES256", "kid": "ec", "crv": "P-256",
			"x": enc(ecKey.X.FillBytes(make([]byte, 32))), "y": enc(ecKey.Y.FillBytes(make([]byte, 32))),
		}}})
	})
	return server.URL, func(audience, ref, algorithm string) string {
		t.Helper()
		now := time.Now()
		payload, err := json.Marshal(map[string]any{
			"iss": server.URL, "aud": audience, "iat": now.Unix(), "nbf": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
			"sub": "repo:acme/build:ref:" + ref, "jti": "workflow-run", "repository": "acme/build", "ref": ref,
		})
		mustOperations(t, err)
		kid := "rsa"
		if algorithm == "ES256" {
			kid = "ec"
		}
		header, err := json.Marshal(map[string]string{"alg": algorithm, "kid": kid})
		mustOperations(t, err)
		body := enc(header) + "." + enc(payload)
		digest := sha256.Sum256([]byte(body))
		if algorithm == "ES256" {
			r, s, err := ecdsa.Sign(rand.Reader, ecKey, digest[:])
			mustOperations(t, err)
			sig := append(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32))...)
			return body + "." + enc(sig)
		}
		sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
		mustOperations(t, err)
		return body + "." + enc(sig)
	}
}

func TestLiveWorkloadOIDCExchange(t *testing.T) {
	f := newOperationsFixture(t)
	f.kernel.Formats().MustRegister(oci.New())
	migration, err := os.ReadFile("../store/postgres/migrations/0032_workload_oidc.sql")
	mustOperations(t, err)
	for range 2 {
		_, err := f.db.Pool().Exec(f.ctx, string(migration))
		mustOperations(t, err)
	}
	mustOperations(t, f.db.Migrate(f.ctx))

	issuer, sign := newWorkloadTestIssuer(t)
	service := auth.NewOIDCService(f.kernel.Auth(), f.db, f.db, nil)
	server := httptest.NewServer(httpapi.NewServer(httpapi.ServerOptions{
		Kernel: f.kernel, OIDC: service, WorkloadOIDC: f.db,
	}).Handler())
	t.Cleanup(server.Close)
	admin, public := client.New(server.URL, f.auth.Token), client.New(server.URL, "")
	endpoint := ociTestEndpoint{server: server, headers: http.Header{"Content-Type": {"application/json"}}}

	user, err := admin.CreateUser(f.ctx, api.CreateUserRequest{Username: "ci-workload", Password: "workload-test-password", Role: "member"})
	mustOperations(t, err)
	userSession, err := public.Login(f.ctx, api.LoginRequest{Username: user.Username, Password: "workload-test-password"})
	mustOperations(t, err)
	const providers = "/api/v1/auth/workload-providers"
	endpoint.request(t, http.MethodGet, providers, "", "", http.StatusUnauthorized)
	endpoint.request(t, http.MethodGet, providers, userSession.Token, "", http.StatusForbidden)
	for _, constraints := range []string{
		`{}`,
		`{"subjectPattern":"*","claimMatches":{"ref":"**"}}`,
		`{"claimMatches":{"iss":"https://token.actions.githubusercontent.com"}}`,
		`{"claimMatches":{"aud":"arka"}}`,
	} {
		var input api.CreateWorkloadOIDCProviderRequest
		mustOperations(t, json.Unmarshal([]byte(constraints), &input))
		input.Name, input.IssuerURL, input.Audience, input.PrincipalUserID = "invalid-policy", issuer, "arka", user.ID
		input.Scopes = []string{"read"}
		body, err := json.Marshal(input)
		mustOperations(t, err)
		endpoint.request(t, http.MethodPost, providers, admin.Token, string(body), http.StatusBadRequest)
	}
	claimOnly, err := admin.CreateWorkloadOIDCProvider(f.ctx, api.CreateWorkloadOIDCProviderRequest{
		Name: "claim-only", IssuerURL: issuer, Audience: "arka", PrincipalUserID: user.ID,
		ClaimMatches: map[string]string{"ref": "refs/heads/main"}, Scopes: []string{"read"},
	})
	mustOperations(t, err)
	for _, body := range []string{
		`{"claimMatches":{}}`,
		`{"claimMatches":{"ref":"*"}}`,
		`{"claimMatches":{"iss":"https://token.actions.githubusercontent.com"}}`,
		`{"claimMatches":{"aud":"arka"}}`,
	} {
		endpoint.request(t, http.MethodPatch, providers+"/"+claimOnly.ID, admin.Token, body, http.StatusBadRequest)
	}
	mustOperations(t, admin.DeleteWorkloadOIDCProvider(f.ctx, claimOnly.ID))
	p, err := admin.CreateWorkloadOIDCProvider(f.ctx, api.CreateWorkloadOIDCProviderRequest{
		Name: "github-build", IssuerURL: issuer, Audience: "arka", PrincipalUserID: user.ID,
		SubjectPattern: "repo:acme/build:ref:refs/heads/*", ClaimMatches: map[string]string{"ref": "refs/heads/main"},
		Scopes: []string{"read"},
	})
	mustOperations(t, err)
	if !p.Enabled || p.MaxTTLSeconds != 900 {
		t.Fatal("provider defaults were not applied")
	}
	for _, body := range []string{
		`{"subjectPattern":"","claimMatches":{}}`,
		`{"subjectPattern":"*","claimMatches":{"ref":"**"}}`,
	} {
		endpoint.request(t, http.MethodPatch, providers+"/"+p.ID, admin.Token, body, http.StatusBadRequest)
	}
	list, err := admin.ListWorkloadOIDCProviders(f.ctx)
	mustOperations(t, err)
	if list.Total != 1 || len(list.Items) != 1 || list.Items[0].ID != p.ID {
		t.Fatal("provider list is inconsistent with create")
	}
	got, err := admin.GetWorkloadOIDCProvider(f.ctx, p.ID)
	mustOperations(t, err)
	if got.Name != p.Name || got.ClaimMatches["ref"] != "refs/heads/main" {
		t.Fatal("provider read failed")
	}
	for _, format := range []string{"raw", "oci"} {
		repo, err := admin.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "federated-" + format, Format: format, Type: "hosted"})
		mustOperations(t, err)
		_, err = admin.UpsertRepositoryGrant(f.ctx, repo.ID, api.UpsertGrantRequest{UserID: user.ID, Permission: "write"})
		mustOperations(t, err)
	}

	const exchangePath = "/api/v1/auth/oidc/exchange"
	jwt := sign("arka", "refs/heads/main", "RS256")
	exchange := func(proof string, scopes []string, ttl *int, expect int) api.ExchangeWorkloadOIDCTokenResponse {
		t.Helper()
		body, err := json.Marshal(api.ExchangeWorkloadOIDCTokenRequest{Provider: p.Name, JWT: proof, Scopes: scopes, TTLSeconds: ttl})
		mustOperations(t, err)
		h, payload := endpoint.request(t, http.MethodPost, exchangePath, "", string(body), expect)
		var out api.ExchangeWorkloadOIDCTokenResponse
		if expect == http.StatusOK {
			mustOperations(t, json.Unmarshal(payload, &out))
			if h.Get("Cache-Control") != "no-store" || out.TokenType != "Bearer" || out.Username != user.Username ||
				out.Provider != p.Name || !strings.HasPrefix(out.Token, "arkat_") {
				t.Fatal("exchange returned an invalid credential or headers")
			}
		} else if h.Get("X-Request-Id") == "" || strings.Contains(string(payload), proof) {
			t.Fatal("exchange error omitted the request ID or exposed the JWT")
		}
		return out
	}
	exchange(sign("wrong", "refs/heads/main", "RS256"), nil, nil, http.StatusUnauthorized)
	exchange(sign("arka", "refs/heads/preview", "RS256"), nil, nil, http.StatusUnauthorized)
	exchange(jwt, []string{"write"}, nil, http.StatusForbidden)
	exchange(jwt, []string{"admin"}, nil, http.StatusUnprocessableEntity)
	exchange(jwt, []string{}, nil, http.StatusUnprocessableEntity)
	falsity, truth := false, true
	_, err = admin.UpdateWorkloadOIDCProvider(f.ctx, p.ID, api.UpdateWorkloadOIDCProviderRequest{Enabled: &falsity})
	mustOperations(t, err)
	exchange(jwt, nil, nil, http.StatusUnauthorized)
	policyID, err := domain.ParseWorkloadOIDCProviderID(p.ID)
	mustOperations(t, err)
	disabledPolicy, err := f.db.GetWorkloadOIDCProvider(f.ctx, policyID)
	mustOperations(t, err)
	maxTTL := 120
	_, err = admin.UpdateWorkloadOIDCProvider(f.ctx, p.ID, api.UpdateWorkloadOIDCProviderRequest{
		Enabled: &truth, MaxTTLSeconds: &maxTTL, Scopes: []string{"read", "write"},
	})
	mustOperations(t, err)
	if _, err := f.db.UpdateWorkloadOIDCProvider(f.ctx, disabledPolicy); !domain.IsCode(err, domain.ErrCodeConflict) {
		t.Fatalf("stale policy update was not rejected: %v", err)
	}
	currentPolicy, err := f.db.GetWorkloadOIDCProvider(f.ctx, policyID)
	mustOperations(t, err)
	expires := time.Now().Add(time.Minute)
	candidate := domain.APIToken{
		ID: domain.NewTokenID(), UserID: currentPolicy.PrincipalUserID, Name: "rollback",
		TokenHash: auth.HashAPIToken("rollback-fixture"), Scopes: []string{"read"}, ExpiresAt: &expires,
	}
	if err := f.db.IssueWorkloadOIDCToken(f.ctx, disabledPolicy, candidate, domain.AuditEvent{}); !domain.IsCode(err, domain.ErrCodeUnauthorized) {
		t.Fatalf("stale policy issuance was not rejected: %v", err)
	}
	if err := f.db.IssueWorkloadOIDCToken(f.ctx, currentPolicy, candidate, domain.AuditEvent{Detail: json.RawMessage("{")}); !domain.IsCode(err, domain.ErrCodeInternal) {
		t.Fatalf("expected issuance to fail when audit persistence failed: %v", err)
	}
	if _, _, err := f.db.FindActiveAPITokenByHash(f.ctx, candidate.TokenHash); !domain.IsCode(err, domain.ErrCodeUnauthorized) {
		t.Fatalf("token survived failed issuance: %v", err)
	}

	_, err = admin.UpdateUser(f.ctx, user.ID, api.UpdateUserRequest{Disabled: &truth})
	mustOperations(t, err)
	exchange(jwt, nil, nil, http.StatusUnauthorized)
	_, err = admin.UpdateUser(f.ctx, user.ID, api.UpdateUserRequest{Disabled: &falsity})
	mustOperations(t, err)

	userClient := client.New(server.URL, userSession.Token)
	generation := func() int64 {
		t.Helper()
		value, err := f.peer.PolicyGeneration(f.ctx, "rbac")
		mustOperations(t, err)
		return value
	}
	initialGeneration := generation()
	personal, err := userClient.CreateMyToken(f.ctx, api.CreateAPITokenRequest{Name: "personal"})
	mustOperations(t, err)
	beforeExchange := generation()
	if beforeExchange <= initialGeneration {
		t.Fatal("normal token creation did not advance RBAC generation")
	}
	shortTTL, longTTL := 25, 3600
	before := time.Now()
	read := exchange(jwt, []string{"read"}, &shortTTL, http.StatusOK)
	esJWT := sign("arka", "refs/heads/main", "ES256")
	write := exchange(esJWT, []string{"write"}, &longTTL, http.StatusOK)
	if !slices.Equal(read.Scopes, []string{"read"}) || !slices.Equal(write.Scopes, []string{"write"}) ||
		read.ExpiresAt.Before(before.Add(time.Minute-time.Second)) || read.ExpiresAt.After(time.Now().Add(time.Minute)) ||
		write.ExpiresAt.Before(before.Add(119*time.Second)) || write.ExpiresAt.After(time.Now().Add(120*time.Second)) {
		t.Fatal("exchange did not enforce scope selection and TTL bounds")
	}

	if generation() != beforeExchange {
		t.Fatal("workload issuance advanced the global RBAC generation")
	}
	myTokens, err := userClient.ListMyTokens(f.ctx)
	mustOperations(t, err)
	if myTokens.Total != 1 || len(myTokens.Items) != 1 || myTokens.Items[0].ID != personal.Token.ID {
		t.Fatal("personal token list included workload credentials")
	}

	const object = "/repository/federated-raw/workload.txt"
	endpoint.request(t, http.MethodPut, object, read.Token, "read cannot write", http.StatusForbidden)
	endpoint.request(t, http.MethodPut, object, write.Token, "workload asset", http.StatusCreated)
	_, raw := endpoint.request(t, http.MethodGet, object, user.Username+":"+read.Token, "", http.StatusOK)
	if string(raw) != "workload asset" {
		t.Fatal("workload token did not read the artifact")
	}
	endpoint.request(t, http.MethodPost, "/api/v1/tokens", write.Token, `{"name":"escalation"}`, http.StatusForbidden)
	endpoint.request(t, http.MethodDelete, "/api/v1/tokens/"+p.ID, write.Token, "", http.StatusForbidden)
	endpoint.request(t, http.MethodGet, providers, write.Token, "", http.StatusForbidden)

	const ociScope = "repository:federated-oci/image:"
	endpoint.request(t, http.MethodGet, ociTokenPath(ociScope+"pull,push"), user.Username+":"+read.Token, "", http.StatusUnauthorized)
	_, ociBody := endpoint.request(t, http.MethodGet, ociTokenPath(ociScope+"pull,push"), user.Username+":"+write.Token, "", http.StatusOK)
	var ociToken struct {
		Token     string `json:"token"`
		ExpiresIn int    `json:"expires_in"`
	}
	mustOperations(t, json.Unmarshal(ociBody, &ociToken))
	if ociToken.Token != write.Token || ociToken.ExpiresIn <= 0 || ociToken.ExpiresIn > maxTTL {
		t.Fatal("OCI response did not preserve the scoped API token and lifetime")
	}
	endpoint.request(t, http.MethodPost, "/v2/federated-oci/image/blobs/uploads/", ociToken.Token, "", http.StatusAccepted)

	events, count, err := f.db.QueryAuditEvents(f.ctx, domain.AuditEventFilter{Action: domain.WorkloadOIDCExchangeAction, Limit: 10})
	mustOperations(t, err)
	if count != 2 || len(events) != 2 {
		t.Fatalf("expected two audited exchanges, got %d", count)
	}
	for _, entry := range events {
		var detail struct {
			ProviderID   string    `json:"providerId"`
			ProviderName string    `json:"providerName"`
			Subject      string    `json:"sub"`
			JWTID        string    `json:"jti"`
			TokenID      string    `json:"tokenId"`
			Scopes       []string  `json:"scopes"`
			ExpiresAt    time.Time `json:"expiresAt"`
		}
		mustOperations(t, json.Unmarshal(entry.Detail, &detail))
		if entry.Actor != user.Username || entry.ResourceID != p.ID || entry.RequestID == "" ||
			detail.ProviderID != p.ID || detail.ProviderName != p.Name || detail.Subject != "repo:acme/build:ref:refs/heads/main" ||
			detail.JWTID != "workflow-run" || detail.TokenID == "" || len(detail.Scopes) != 1 || detail.ExpiresAt.IsZero() ||
			strings.Contains(string(entry.Detail), jwt) || strings.Contains(string(entry.Detail), esJWT) || strings.Contains(string(entry.Detail), read.Token) || strings.Contains(string(entry.Detail), write.Token) {
			t.Fatal("unexpected or secret-bearing exchange audit event")
		}
	}

	readToken, _, err := f.db.FindActiveAPITokenByHash(f.ctx, auth.HashAPIToken(read.Token))
	mustOperations(t, err)
	beforeRevocation := generation()
	mustOperations(t, userClient.RevokeToken(f.ctx, readToken.ID.String()))
	if generation() <= beforeRevocation {
		t.Fatal("revoking an active workload credential did not invalidate RBAC")
	}
	endpoint.request(t, http.MethodGet, object, read.Token, "", http.StatusUnauthorized)
	_, err = f.db.Pool().Exec(f.ctx, "UPDATE api_tokens SET expires_at=now() WHERE token_hash=$1", auth.HashAPIToken(write.Token))
	mustOperations(t, err)
	endpoint.request(t, http.MethodGet, object, write.Token, "", http.StatusUnauthorized)
	endpoint.request(t, http.MethodGet, ociTokenPath(ociScope+"pull"), user.Username+":"+write.Token, "", http.StatusUnauthorized)

	beforePrune := generation()
	bound := exchange(jwt, []string{"read"}, nil, http.StatusOK)
	if generation() != beforePrune {
		t.Fatal("expired workload cleanup advanced the global RBAC generation")
	}
	assertTokenRow := func(credential string, want bool) {
		t.Helper()
		var exists bool
		mustOperations(t, f.peer.Pool().QueryRow(f.ctx, `SELECT EXISTS(SELECT 1 FROM api_tokens WHERE token_hash=$1)`,
			auth.HashAPIToken(credential)).Scan(&exists))
		if exists != want {
			t.Fatalf("token row exists=%v, want %v", exists, want)
		}
	}
	assertTokenRow(write.Token, false)
	endpoint.request(t, http.MethodGet, object, bound.Token, "", http.StatusOK)
	boundToken, _, err := f.db.FindActiveAPITokenByHash(f.ctx, auth.HashAPIToken(bound.Token))
	mustOperations(t, err)
	if boundToken.WorkloadProviderID == nil || *boundToken.WorkloadProviderID != policyID {
		t.Fatal("issued token is missing its provider binding")
	}
	_, err = admin.UpdateWorkloadOIDCProvider(f.ctx, p.ID, api.UpdateWorkloadOIDCProviderRequest{Enabled: &falsity})
	mustOperations(t, err)
	if generation() <= beforePrune {
		t.Fatal("provider disable did not advance the global RBAC generation")
	}
	endpoint.request(t, http.MethodGet, object, bound.Token, "", http.StatusUnauthorized)
	if _, err := f.peer.GetActiveAPITokenByID(f.ctx, boundToken.ID, boundToken.UserID); !domain.IsCode(err, domain.ErrCodeUnauthorized) {
		t.Fatalf("token recheck accepted a disabled provider: %v", err)
	}
	_, err = admin.UpdateWorkloadOIDCProvider(f.ctx, p.ID, api.UpdateWorkloadOIDCProviderRequest{Enabled: &truth})
	mustOperations(t, err)
	endpoint.request(t, http.MethodGet, object, bound.Token, "", http.StatusUnauthorized)

	cleared := map[string]string{}
	got, err = admin.UpdateWorkloadOIDCProvider(f.ctx, p.ID, api.UpdateWorkloadOIDCProviderRequest{ClaimMatches: &cleared})
	mustOperations(t, err)
	if len(got.ClaimMatches) != 0 {
		t.Fatal("patch did not clear claim match policy")
	}
	toDelete := exchange(jwt, nil, nil, http.StatusOK)
	endpoint.request(t, http.MethodGet, object, toDelete.Token, "", http.StatusOK)
	beforeDelete := generation()
	mustOperations(t, admin.DeleteWorkloadOIDCProvider(f.ctx, p.ID))
	if generation() <= beforeDelete {
		t.Fatal("provider deletion did not advance the global RBAC generation")
	}
	endpoint.request(t, http.MethodGet, object, toDelete.Token, "", http.StatusUnauthorized)
	assertTokenRow(toDelete.Token, false)
	assertTokenRow(bound.Token, false)
	assertTokenRow(personal.Plaintext, true)
	endpoint.request(t, http.MethodGet, fmt.Sprintf("%s/%s", providers, p.ID), admin.Token, "", http.StatusNotFound)
	exchange(jwt, nil, nil, http.StatusUnauthorized)
}
