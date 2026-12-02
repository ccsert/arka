package auth

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const oidcFederatedPasswordSentinel = "!oidc-federated!"

type oidcDiscoveryDoc struct {
	JWKSURI               string `json:"jwks_uri"`
	keys                  *keySet
	workload              bool
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	UserInfoEndpoint      string `json:"userinfo_endpoint"`
}

type discoveryKey struct {
	issuer, jwksURL string
	workload        bool // Separate the caches across the two outbound trust policies.
}

type discoveryFlight struct {
	done chan struct{}
	doc  oidcDiscoveryDoc
	err  error
}

type cachedDiscovery struct {
	doc       oidcDiscoveryDoc
	expiresAt time.Time
}

type oidcStateClaims struct {
	Provider    string `json:"prv"`
	SealedVerif string `json:"cv"`
	Nonce       string `json:"nonce"`
	Exp         int64  `json:"exp"`
}

type oidcTokenResponse struct {
	AccessToken      string `json:"access_token"`
	TokenType        string `json:"token_type"`
	IDToken          string `json:"id_token"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

type oidcClaims struct {
	Subject           string   `json:"sub"`
	PreferredUsername string   `json:"preferred_username"`
	Name              string   `json:"name"`
	Email             string   `json:"email"`
	Groups            []string `json:"groups"`
	Roles             []string `json:"roles"`
	Nonce             string   `json:"nonce"`
}

type oidcLoginStore interface {
	spi.OIDCStore
	ConsumeOIDCNonce(context.Context, [32]byte, time.Time) (bool, error)
}

// OIDCService implements a pure standard-library OpenID Connect Authorization Code + PKCE (S256) client.
type OIDCService struct {
	auth                   *Service
	oidcStore              oidcLoginStore
	idStore                spi.IdentityStore
	teamStore              spi.TeamStore
	httpClient             *http.Client
	workloadClient         *http.Client
	workloadLoopbackClient *http.Client
	signingKey             []byte
	stateTTL               time.Duration

	mu          sync.Mutex
	discCache   map[discoveryKey]cachedDiscovery
	discFlights map[discoveryKey]*discoveryFlight
}

func NewOIDCService(authSvc *Service, oidcStore oidcLoginStore, idStore spi.IdentityStore, httpClient *http.Client) *OIDCService {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	var key []byte
	if authSvc != nil {
		key = authSvc.signingKey
	}
	teams, _ := idStore.(spi.TeamStore)
	// Preserve the browser login transport, including enterprise proxies,
	// while blocking redirects so credentials cannot follow them.
	browserClient := *httpClient
	browserClient.CheckRedirect = oidcNoRedirect
	return &OIDCService{
		auth:                   authSvc,
		oidcStore:              oidcStore,
		idStore:                idStore,
		teamStore:              teams,
		httpClient:             &browserClient,
		workloadClient:         newWorkloadOIDCHTTPClient(httpClient, false),
		workloadLoopbackClient: newWorkloadOIDCHTTPClient(httpClient, true),
		signingKey:             key,
		stateTTL:               10 * time.Minute,
		discCache:              make(map[discoveryKey]cachedDiscovery),
		discFlights:            make(map[discoveryKey]*discoveryFlight),
	}
}

// StartLogin discovers the provider's endpoints, generates a PKCE S256 challenge and
// HMAC-SHA256 signed state token, and returns (authorizationURL, stateToken, error).
func (s *OIDCService) StartLogin(ctx context.Context, providerName string) (string, string, error) {
	providerName = strings.TrimSpace(providerName)
	if providerName == "" {
		return "", "", domain.InvalidInput("oidc provider name is required")
	}

	provider, err := s.oidcStore.GetOIDCProviderByName(ctx, providerName)
	if err != nil {
		return "", "", err
	}
	if !provider.Enabled {
		return "", "", domain.InvalidState("oidc provider is disabled")
	}

	disc, err := s.discover(ctx, provider.IssuerURL)
	if err != nil {
		return "", "", err
	}

	codeVerifier, err := randomURLToken(32)
	if err != nil {
		return "", "", domain.Internal("generate pkce verifier", err)
	}
	nonce, err := randomURLToken(16)
	if err != nil {
		return "", "", domain.Internal("generate oidc nonce", err)
	}

	stateToken, err := s.mintStateToken(provider.Name, codeVerifier, nonce)
	if err != nil {
		return "", "", domain.Internal("mint oidc state token", err)
	}

	authURL, err := url.Parse(disc.AuthorizationEndpoint)
	if err != nil {
		return "", "", domain.UpstreamError("invalid oidc authorization_endpoint", err)
	}

	scopes := provider.Scopes
	if len(scopes) == 0 {
		scopes = []string{"openid", "profile", "email"}
	}

	q := authURL.Query()
	q.Set("response_type", "code")
	q.Set("client_id", provider.ClientID)
	q.Set("redirect_uri", provider.RedirectURL)
	q.Set("scope", strings.Join(scopes, " "))
	q.Set("state", stateToken)
	q.Set("nonce", nonce)
	q.Set("code_challenge", pkceS256Challenge(codeVerifier))
	q.Set("code_challenge_method", "S256")
	authURL.RawQuery = q.Encode()

	return authURL.String(), stateToken, nil
}

// CompleteCallback validates the signed state token, exchanges the authorization code with
// the PKCE code_verifier, resolves identity claims from UserInfo/ID token, maps groups to
// Arka roles, provisions or loads the local user, and mints a canonical arka1.* session token.
func (s *OIDCService) CompleteCallback(ctx context.Context, providerName, code, stateToken string) (domain.User, string, time.Time, error) {
	providerName = strings.TrimSpace(providerName)
	code = strings.TrimSpace(code)
	stateToken = strings.TrimSpace(stateToken)
	if providerName == "" || code == "" || stateToken == "" {
		return domain.User{}, "", time.Time{}, domain.InvalidInput("provider, code, and state are required")
	}

	stateClaims, codeVerifier, err := s.verifyStateToken(stateToken, providerName)
	if err != nil {
		return domain.User{}, "", time.Time{}, err
	}

	consumed, err := s.oidcStore.ConsumeOIDCNonce(ctx, sha256.Sum256([]byte(stateClaims.Nonce)), time.Unix(stateClaims.Exp, 0))
	if err != nil {
		return domain.User{}, "", time.Time{}, err
	}
	if !consumed {
		return domain.User{}, "", time.Time{}, domain.Unauthorized("unknown or consumed oidc nonce")
	}
	provider, err := s.oidcStore.GetOIDCProviderByName(ctx, providerName)
	if err != nil {
		return domain.User{}, "", time.Time{}, err
	}
	if !provider.Enabled {
		return domain.User{}, "", time.Time{}, domain.InvalidState("oidc provider is disabled")
	}

	disc, err := s.discover(ctx, provider.IssuerURL)
	if err != nil {
		return domain.User{}, "", time.Time{}, err
	}

	tokResp, err := s.exchangeCode(ctx, disc.TokenEndpoint, provider, code, codeVerifier)
	if err != nil {
		return domain.User{}, "", time.Time{}, err
	}

	claims, err := s.resolveClaims(ctx, disc, provider, tokResp, stateClaims.Nonce)
	if err != nil {
		return domain.User{}, "", time.Time{}, err
	}

	username := firstNonEmpty(claims.PreferredUsername, claims.Email, claims.Subject)
	if username == "" {
		return domain.User{}, "", time.Time{}, domain.Unauthorized("oidc identity claims missing username or subject")
	}
	displayName := firstNonEmpty(claims.Name, username)
	role := mapOIDCRole(provider, claims)

	user, err := s.ensureUser(ctx, username, displayName, claims.Email)
	if err != nil {
		return domain.User{}, "", time.Time{}, err
	}
	if user.Disabled {
		return domain.User{}, "", time.Time{}, domain.Forbidden("user account is disabled")
	}

	if user.PasswordHash != oidcFederatedPasswordSentinel {
		return domain.User{}, "", time.Time{}, domain.Forbidden("username is already assigned to another authentication method")
	}
	user.DisplayName, user.Email, user.Role = displayName, claims.Email, role
	groups := append(append([]string(nil), claims.Groups...), claims.Roles...)
	user, err = syncFederatedIdentity(ctx, s.idStore, s.teamStore, user, "oidc", groups)
	if err != nil {
		return domain.User{}, "", time.Time{}, err
	}
	return s.auth.issueUserSession(ctx, user)
}

func (s *OIDCService) SetTeamStore(store spi.TeamStore) { s.teamStore = store }

func (s *OIDCService) discover(ctx context.Context, issuerURL string) (oidcDiscoveryDoc, error) {
	return s.discoverOIDC(ctx, discoveryKey{issuer: issuerURL})
}

func (s *OIDCService) discoverOIDC(ctx context.Context, key discoveryKey) (oidcDiscoveryDoc, error) {
	if !key.validEndpoint(key.issuer) ||
		(key.jwksURL != "" && !key.validEndpoint(key.jwksURL)) {
		return oidcDiscoveryDoc{}, domain.InvalidInput("invalid oidc issuer or JWKS URL")
	}
	now := time.Now()
	s.mu.Lock()
	if cached, ok := s.discCache[key]; ok && now.Before(cached.expiresAt) {
		s.mu.Unlock()
		return cached.doc, nil
	}
	if flight := s.discFlights[key]; flight != nil {
		s.mu.Unlock()
		select {
		case <-flight.done:
			return flight.doc, flight.err
		case <-ctx.Done():
			return oidcDiscoveryDoc{}, ctx.Err()
		}
	}
	for k, entry := range s.discCache {
		if !now.Before(entry.expiresAt) {
			delete(s.discCache, k)
		}
	}
	if len(s.discCache)+len(s.discFlights) >= issuerCacheLimit {
		s.mu.Unlock()
		return oidcDiscoveryDoc{}, domain.UpstreamError("oidc issuer cache capacity reached", nil)
	}
	flight := &discoveryFlight{done: make(chan struct{})}
	s.discFlights[key] = flight
	s.mu.Unlock()

	doc := oidcDiscoveryDoc{Issuer: key.issuer, JWKSURI: key.jwksURL}
	var err error
	if key.jwksURL == "" {
		doc, err = s.fetchDiscovery(ctx, key)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		doc.workload = key.workload
		doc.keys = &keySet{}
		s.discCache[key] = cachedDiscovery{doc: doc, expiresAt: time.Now().Add(jwksLifetime)}
	}
	flight.doc, flight.err = doc, err
	delete(s.discFlights, key)
	close(flight.done)
	return doc, err
}

func (s *OIDCService) fetchDiscovery(ctx context.Context, key discoveryKey) (oidcDiscoveryDoc, error) {
	wellKnown := strings.TrimRight(key.issuer, "/") + "/.well-known/openid-configuration"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, wellKnown, nil)
	if err != nil {
		return oidcDiscoveryDoc{}, domain.UpstreamError("build oidc discovery request", err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := s.oidcClient(key.issuer, key.workload).Do(req)
	if err != nil {
		return oidcDiscoveryDoc{}, domain.UpstreamError("fetch oidc discovery document", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return oidcDiscoveryDoc{}, domain.UpstreamError(fmt.Sprintf("oidc discovery returned HTTP %d", resp.StatusCode), nil)
	}
	var doc oidcDiscoveryDoc
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 || json.Unmarshal(raw, &doc) != nil {
		return oidcDiscoveryDoc{}, domain.UpstreamError("decode oidc discovery document", err)
	}
	if doc.Issuer != key.issuer || !key.validEndpoint(doc.JWKSURI) {
		return oidcDiscoveryDoc{}, domain.UpstreamError("invalid oidc discovery issuer or endpoints", nil)
	}
	if !key.workload && (!validOIDCEndpoint(doc.AuthorizationEndpoint) ||
		!validOIDCEndpoint(doc.TokenEndpoint) ||
		(doc.UserInfoEndpoint != "" && !validOIDCEndpoint(doc.UserInfoEndpoint))) {
		return oidcDiscoveryDoc{}, domain.UpstreamError("invalid oidc login discovery endpoints", nil)
	}
	return doc, nil
}

func (s *OIDCService) exchangeCode(ctx context.Context, tokenEndpoint string, provider domain.OIDCProvider, code, codeVerifier string) (oidcTokenResponse, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", provider.RedirectURL)
	form.Set("client_id", provider.ClientID)
	form.Set("code_verifier", codeVerifier)
	if provider.ClientSecret != "" {
		form.Set("client_secret", provider.ClientSecret)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return oidcTokenResponse{}, domain.UpstreamError("build oidc token request", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return oidcTokenResponse{}, domain.UpstreamError("exchange oidc authorization code", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return oidcTokenResponse{}, domain.UpstreamError("read oidc token response", err)
	}

	var tok oidcTokenResponse
	if err := json.Unmarshal(body, &tok); err != nil {
		if resp.StatusCode >= 400 {
			return oidcTokenResponse{}, domain.UpstreamError(fmt.Sprintf("oidc token endpoint returned HTTP %d", resp.StatusCode), nil)
		}
		return oidcTokenResponse{}, domain.UpstreamError("decode oidc token response", err)
	}
	if resp.StatusCode >= 400 || tok.Error != "" {
		msg := tok.Error
		if tok.ErrorDescription != "" {
			msg = msg + ": " + tok.ErrorDescription
		}
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return oidcTokenResponse{}, domain.UpstreamError("oidc token exchange failed: "+msg, nil)
	}
	return tok, nil
}

func (s *OIDCService) resolveClaims(ctx context.Context, doc oidcDiscoveryDoc, provider domain.OIDCProvider, tok oidcTokenResponse, expectedNonce string) (oidcClaims, error) {
	claims, err := s.verifyIDToken(ctx, tok.IDToken, doc, provider, expectedNonce)
	if err != nil {
		return oidcClaims{}, err
	}
	if doc.UserInfoEndpoint != "" && tok.AccessToken != "" {
		info, err := s.fetchUserInfo(ctx, doc.UserInfoEndpoint, tok.AccessToken)
		if err != nil {
			return oidcClaims{}, err
		}
		if info.Subject != claims.Subject {
			return oidcClaims{}, domain.Unauthorized("oidc userinfo subject mismatch")
		}
		claims = mergeOIDCClaims(claims, info)
	}
	return claims, nil
}

func (s *OIDCService) fetchUserInfo(ctx context.Context, endpoint, accessToken string) (oidcClaims, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return oidcClaims{}, domain.UpstreamError("build oidc userinfo request", err)
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return oidcClaims{}, domain.UpstreamError("fetch oidc userinfo", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return oidcClaims{}, domain.UpstreamError(fmt.Sprintf("oidc userinfo returned HTTP %d", resp.StatusCode), nil)
	}

	var claims oidcClaims
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&claims); err != nil {
		return oidcClaims{}, domain.UpstreamError("decode oidc userinfo", err)
	}
	return claims, nil
}

func (s *OIDCService) ensureUser(ctx context.Context, username, displayName, email string) (domain.User, error) {
	u, err := s.idStore.GetUserByUsername(ctx, username)
	if err == nil {
		return u, nil
	}
	if !domain.IsCode(err, domain.ErrCodeNotFound) {
		return domain.User{}, err
	}

	created, createErr := s.idStore.CreateUser(ctx, domain.User{
		ID:           domain.NewUserID(),
		Username:     username,
		DisplayName:  displayName,
		Email:        email,
		Role:         domain.RoleMember,
		PasswordHash: oidcFederatedPasswordSentinel,
		Disabled:     false,
	})
	if createErr == nil {
		return created, nil
	}
	if domain.IsCode(createErr, domain.ErrCodeConflict) {
		return s.idStore.GetUserByUsername(ctx, username)
	}
	return domain.User{}, createErr
}

func (s *OIDCService) mintStateToken(providerName, codeVerifier, nonce string) (string, error) {
	sealed, err := s.sealSecret(codeVerifier)
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(oidcStateClaims{
		Provider:    providerName,
		SealedVerif: sealed,
		Nonce:       nonce,
		Exp:         time.Now().UTC().Add(s.stateTTL).Unix(),
	})
	if err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	sig := s.signState(encoded)
	return "arkastate1." + encoded + "." + sig, nil
}

func (s *OIDCService) verifyStateToken(raw, expectedProvider string) (oidcStateClaims, string, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 || parts[0] != "arkastate1" {
		return oidcStateClaims{}, "", domain.Unauthorized("invalid oidc state token format")
	}
	expectedSig := s.signState(parts[1])
	if !hmac.Equal([]byte(parts[2]), []byte(expectedSig)) {
		return oidcStateClaims{}, "", domain.Unauthorized("invalid oidc state token signature")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return oidcStateClaims{}, "", domain.Unauthorized("corrupt oidc state token payload")
	}
	var claims oidcStateClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return oidcStateClaims{}, "", domain.Unauthorized("invalid oidc state token claims")
	}
	if claims.Nonce == "" || time.Now().UTC().Unix() >= claims.Exp {
		return oidcStateClaims{}, "", domain.Unauthorized("oidc state token expired")
	}
	if claims.Provider != expectedProvider {
		return oidcStateClaims{}, "", domain.Unauthorized("oidc state token provider mismatch")
	}
	verifier, err := s.openSecret(claims.SealedVerif)
	if err != nil {
		return oidcStateClaims{}, "", domain.Unauthorized("corrupt oidc pkce verifier in state")
	}
	return claims, verifier, nil
}

func (s *OIDCService) signState(encoded string) string {
	mac := hmac.New(sha256.New, s.signingKey)
	_, _ = mac.Write([]byte("oidc-state:"))
	_, _ = mac.Write([]byte(encoded))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *OIDCService) pkceCipher() (cipher.AEAD, error) {
	h := sha256.New()
	_, _ = h.Write([]byte("oidc-pkce-key:"))
	_, _ = h.Write(s.signingKey)
	block, err := aes.NewCipher(h.Sum(nil))
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func (s *OIDCService) sealSecret(plaintext string) (string, error) {
	aead, err := s.pkceCipher()
	if err != nil {
		return "", err
	}
	iv := make([]byte, aead.NonceSize())
	if _, err := rand.Read(iv); err != nil {
		return "", err
	}
	sealed := aead.Seal(iv, iv, []byte(plaintext), nil)
	return base64.RawURLEncoding.EncodeToString(sealed), nil
}

func (s *OIDCService) openSecret(encoded string) (string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return "", err
	}
	aead, err := s.pkceCipher()
	if err != nil {
		return "", err
	}
	ns := aead.NonceSize()
	if len(raw) < ns {
		return "", fmt.Errorf("ciphertext too short")
	}
	plain, err := aead.Open(nil, raw[:ns], raw[ns:], nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

func pkceS256Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func randomURLToken(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func mergeOIDCClaims(base, overlay oidcClaims) oidcClaims {
	out := base
	if overlay.Subject != "" {
		out.Subject = overlay.Subject
	}
	if overlay.PreferredUsername != "" {
		out.PreferredUsername = overlay.PreferredUsername
	}
	if overlay.Name != "" {
		out.Name = overlay.Name
	}
	if overlay.Email != "" {
		out.Email = overlay.Email
	}
	if len(overlay.Groups) > 0 {
		out.Groups = append(append([]string(nil), out.Groups...), overlay.Groups...)
	}
	if len(overlay.Roles) > 0 {
		out.Roles = append(append([]string(nil), out.Roles...), overlay.Roles...)
	}
	return out
}

func mapOIDCRole(provider domain.OIDCProvider, claims oidcClaims) domain.Role {
	if len(provider.AdminGroups) > 0 {
		adminSet := make(map[string]struct{}, len(provider.AdminGroups))
		for _, g := range provider.AdminGroups {
			g = strings.TrimSpace(g)
			if g != "" {
				adminSet[g] = struct{}{}
			}
		}
		for _, g := range claims.Groups {
			if _, ok := adminSet[strings.TrimSpace(g)]; ok {
				return domain.RoleAdmin
			}
		}
		for _, r := range claims.Roles {
			if _, ok := adminSet[strings.TrimSpace(r)]; ok {
				return domain.RoleAdmin
			}
		}
	}
	if provider.DefaultRole.Valid() {
		return provider.DefaultRole
	}
	return domain.RoleMember
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
