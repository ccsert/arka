package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"golang.org/x/crypto/bcrypt"
)

type ctxKey int

const (
	principalKey ctxKey = iota + 1
	requestIDKey
	resourceScopeKey
	clientIPKey
	assetOriginKey
)

func WithPrincipal(ctx context.Context, p domain.Principal) context.Context {
	return context.WithValue(ctx, principalKey, p)
}

func PrincipalFrom(ctx context.Context) domain.Principal {
	if p, ok := ctx.Value(principalKey).(domain.Principal); ok {
		return p
	}
	return domain.AnonymousPrincipal()
}

func WithRequestID(ctx context.Context, reqID string) context.Context {
	return context.WithValue(ctx, requestIDKey, reqID)
}

func RequestIDFrom(ctx context.Context) string {
	if id, ok := ctx.Value(requestIDKey).(string); ok {
		return id
	}
	return ""
}

func WithClientIP(ctx context.Context, ip string) context.Context {
	return context.WithValue(ctx, clientIPKey, ip)
}

func ClientIPFrom(ctx context.Context) string {
	ip, _ := ctx.Value(clientIPKey).(string)
	return ip
}

func WithAssetOrigin(ctx context.Context, origin string) context.Context {
	return context.WithValue(ctx, assetOriginKey, origin)
}

func AssetOriginFrom(ctx context.Context) string {
	origin, _ := ctx.Value(assetOriginKey).(string)
	return origin
}

// Service provides single-format session tokens, API tokens, Basic Auth (Nexus compatible), and fail-closed RBAC.
type Service struct {
	store      spi.IdentityStore
	teams      spi.TeamStore
	grants     spi.RBACGrantStore
	ldap       LDAPAuthenticator
	signingKey []byte
	tokenTTL   time.Duration
}

func NewService(store spi.IdentityStore, signingKey string, tokenTTL time.Duration) *Service {
	if tokenTTL <= 0 {
		tokenTTL = 24 * time.Hour
	}
	svc := &Service{
		store:      store,
		signingKey: []byte(signingKey),
		tokenTTL:   tokenTTL,
	}
	svc.teams, _ = store.(spi.TeamStore)
	svc.grants, _ = store.(spi.RBACGrantStore)
	return svc
}

func (s *Service) SetTeamStore(store spi.TeamStore)            { s.teams = store }
func (s *Service) SetLDAPAuthenticator(ldap LDAPAuthenticator) { s.ldap = ldap }

func (s *Service) resolveEffectivePrincipal(ctx context.Context, user domain.User, method string) (domain.Principal, error) {
	if user.Disabled {
		return domain.Principal{}, domain.Unauthorized("account unavailable")
	}
	p := domain.Principal{UserID: user.ID, Username: user.Username, Role: user.Role, Authenticated: true, AuthMethod: method}
	if s.teams == nil {
		return p, nil
	}
	teams, err := s.teams.ListUserTeams(ctx, user.ID)
	if err != nil {
		return domain.Principal{}, err
	}
	for _, team := range teams {
		p.Teams = append(p.Teams, team.Name)
		if team.Role == domain.RoleAdmin {
			p.Role = domain.RoleAdmin
		}
	}
	return p, nil
}

func HashPassword(password string) (string, error) {
	if len(password) < 8 {
		return "", domain.InvalidInput("password must be at least 8 characters")
	}
	b, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", domain.Internal("hash password", err)
	}
	return string(b), nil
}

func VerifyPassword(hash, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

func IsFederatedPasswordHash(hash string) bool {
	return hash == oidcFederatedPasswordSentinel || hash == ldapFederatedPasswordSentinel
}

type sessionClaims struct {
	UserID   string   `json:"uid"`
	Username string   `json:"sub"`
	Role     string   `json:"role"`
	Exp      int64    `json:"exp"`
	Teams    []string `json:"teams,omitempty"`
}

// IssueSessionToken mints a single canonical v1 signed token ("arka1.<payload>.<sig>").
func (s *Service) IssueSessionToken(u domain.User) (string, time.Time, error) {
	return s.issueSessionToken(u, nil)
}

func (s *Service) issueSessionToken(u domain.User, teams []string) (string, time.Time, error) {
	exp := time.Now().UTC().Add(s.tokenTTL)
	payload, err := json.Marshal(sessionClaims{
		UserID:   u.ID.String(),
		Username: u.Username,
		Role:     string(u.Role),
		Exp:      exp.Unix(),
		Teams:    teams,
	})
	if err != nil {
		return "", time.Time{}, err
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	sig := s.sign(encoded)
	return "arka1." + encoded + "." + sig, exp, nil
}

func (s *Service) ParseSessionToken(raw string) (domain.Principal, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 || parts[0] != "arka1" {
		return domain.Principal{}, domain.Unauthorized("invalid session token format")
	}
	expectedSig := s.sign(parts[1])
	if !hmac.Equal([]byte(parts[2]), []byte(expectedSig)) {
		return domain.Principal{}, domain.Unauthorized("invalid session token signature")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return domain.Principal{}, domain.Unauthorized("corrupt session token payload")
	}
	var claims sessionClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return domain.Principal{}, domain.Unauthorized("invalid session token claims")
	}
	if time.Now().UTC().Unix() > claims.Exp {
		return domain.Principal{}, domain.Unauthorized("session token expired")
	}
	uid, err := domain.ParseUserID(claims.UserID)
	if err != nil {
		return domain.Principal{}, domain.Unauthorized("invalid user id in token")
	}
	return domain.Principal{
		UserID:        uid,
		Username:      claims.Username,
		Role:          domain.Role(claims.Role),
		Authenticated: true,
		AuthMethod:    "session",
		Teams:         claims.Teams,
	}, nil
}

func (s *Service) sign(encoded string) string {
	mac := hmac.New(sha256.New, s.signingKey)
	_, _ = mac.Write([]byte(encoded))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// GenerateAPIToken creates a high-entropy token ("arkat_<prefix>_<secret>") and returns (plaintext, prefix, sha256Hash).
func GenerateAPIToken() (plaintext, prefix, hash string, err error) {
	buf := make([]byte, 24)
	if _, err = rand.Read(buf); err != nil {
		return "", "", "", err
	}
	raw := base64.RawURLEncoding.EncodeToString(buf)
	prefix = raw[:8]
	plaintext = "arkat_" + raw
	sum := sha256.Sum256([]byte(plaintext))
	hash = hex.EncodeToString(sum[:])
	return plaintext, prefix, hash, nil
}

func HashAPIToken(plaintext string) string {
	sum := sha256.Sum256([]byte(plaintext))
	return hex.EncodeToString(sum[:])
}

func (s *Service) authenticatePassword(ctx context.Context, username, password string) (domain.User, error) {
	username = strings.TrimSpace(username)
	invalid := domain.Unauthorized("invalid username or password")
	if username == "" || password == "" || s.store == nil {
		return domain.User{}, invalid
	}
	user, err := s.store.GetUserByUsername(ctx, username)
	if err == nil {
		if user.Disabled {
			return domain.User{}, invalid
		}
		switch user.PasswordHash {
		case oidcFederatedPasswordSentinel:
			return domain.User{}, invalid
		case ldapFederatedPasswordSentinel:
		default:
			if VerifyPassword(user.PasswordHash, password) {
				return user, nil
			}
			return domain.User{}, invalid
		}
	} else if !domain.IsCode(err, domain.ErrCodeNotFound) {
		return domain.User{}, err
	}
	if s.ldap != nil {
		return s.ldap.Authenticate(ctx, username, password)
	}
	return domain.User{}, invalid
}

func (s *Service) issueUserSession(ctx context.Context, user domain.User) (domain.User, string, time.Time, error) {
	p, err := s.resolveEffectivePrincipal(ctx, user, "session")
	if err != nil {
		return domain.User{}, "", time.Time{}, err
	}
	user.Role = p.Role
	tok, exp, err := s.issueSessionToken(user, p.Teams)
	if err != nil {
		return domain.User{}, "", time.Time{}, domain.Internal("issue token", err)
	}
	return user, tok, exp, nil
}

func (s *Service) Login(ctx context.Context, username, password string) (domain.User, string, time.Time, error) {
	user, err := s.authenticatePassword(ctx, username, password)
	if err != nil {
		return domain.User{}, "", time.Time{}, err
	}
	return s.issueUserSession(ctx, user)
}

// RefreshPrincipal resolves role and team membership against the current store snapshot.
func (s *Service) RefreshPrincipal(ctx context.Context, actor domain.Principal) (domain.Principal, error) {
	if !actor.PublishRepoID.IsZero() {
		return domain.Principal{}, domain.Unauthorized("publication token cannot refresh a session")
	}
	if !actor.Authenticated || actor.UserID.IsZero() || s.store == nil {
		return domain.Principal{}, domain.Unauthorized("account unavailable")
	}
	user, err := s.store.GetUser(ctx, actor.UserID)
	if domain.IsCode(err, domain.ErrCodeNotFound) {
		return domain.Principal{}, domain.Unauthorized("account unavailable")
	}
	if err != nil {
		return domain.Principal{}, err
	}
	p, err := s.resolveEffectivePrincipal(ctx, user, actor.AuthMethod)
	p.APITokenPermission = actor.APITokenPermission
	p.APITokenID = actor.APITokenID
	p.WorkloadTokenExpiresAt = actor.WorkloadTokenExpiresAt
	return p, err
}

// AuthenticateRequest resolves Bearer tokens, Basic Auth, and native repository API tokens.
func (s *Service) AuthenticateRequest(ctx context.Context, r *http.Request) (domain.Principal, error) {
	return s.authenticateRequest(ctx, r, strings.HasPrefix(r.URL.Path, "/repository/"))
}

// AuthenticateArtifactRequest also accepts a native API token as the Authorization value.
func (s *Service) AuthenticateArtifactRequest(ctx context.Context, r *http.Request) (domain.Principal, error) {
	return s.authenticateRequest(ctx, r, true)
}

func (s *Service) authenticateRequest(ctx context.Context, r *http.Request, allowRawToken bool) (domain.Principal, error) {
	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	if authz == "" {
		if strings.HasPrefix(r.URL.Path, "/repository/") {
			if apiKey := strings.TrimSpace(r.Header.Get("X-NuGet-ApiKey")); apiKey != "" {
				if !strings.HasPrefix(apiKey, "arkat_") {
					return domain.Principal{}, domain.Unauthorized("invalid API key")
				}
				return s.authenticateAPIToken(ctx, r, apiKey)
			}
		}
		return domain.AnonymousPrincipal(), nil
	}
	// Some repository protocols send the API token directly as the header value.
	if allowRawToken && strings.HasPrefix(authz, "arkat_") {
		return s.authenticateAPIToken(ctx, r, authz)
	}
	if strings.HasPrefix(authz, "Bearer ") {
		raw := strings.TrimSpace(strings.TrimPrefix(authz, "Bearer "))
		if strings.HasPrefix(raw, "arkat_") {
			return s.authenticateAPIToken(ctx, r, raw)
		}
		p, err := s.ParseSessionToken(raw)
		if err != nil || s.store == nil {
			return p, err
		}
		user, err := s.store.GetUser(ctx, p.UserID)
		if domain.IsCode(err, domain.ErrCodeNotFound) {
			return domain.Principal{}, domain.Unauthorized("account unavailable")
		}
		if err != nil {
			return domain.Principal{}, err
		}
		return s.resolveEffectivePrincipal(ctx, user, "session")
	}
	if strings.HasPrefix(authz, "Basic ") {
		user, pass, ok := r.BasicAuth()
		if !ok {
			return domain.Principal{}, domain.Unauthorized("malformed basic authorization header")
		}
		// Allow using an API token as the Basic password (standard CI / Maven settings.xml ergonomics).
		if strings.HasPrefix(pass, "arkat_") {
			return s.authenticateAPIToken(ctx, r, pass)
		}
		u, err := s.authenticatePassword(ctx, user, pass)
		if err != nil {
			return domain.Principal{}, err
		}
		return s.resolveEffectivePrincipal(ctx, u, "basic")
	}
	return domain.Principal{}, domain.Unauthorized("unsupported authorization scheme")
}

func (s *Service) authenticateAPIToken(ctx context.Context, r *http.Request, raw string) (domain.Principal, error) {
	if s.store == nil {
		return domain.Principal{}, domain.Unauthorized("account unavailable")
	}
	tok, user, err := s.store.FindActiveAPITokenByHash(ctx, HashAPIToken(raw))
	if err != nil {
		return domain.Principal{}, err
	}
	p, err := s.resolveEffectivePrincipal(ctx, user, "token")
	if err != nil {
		return domain.Principal{}, err
	}
	if strings.HasPrefix(tok.TokenPrefix, domain.RepositoryPublishTokenPrefix+"_") {
		if !publicationRequest(r) || p.Role == domain.RoleAdmin || len(tok.Scopes) != 1 {
			return domain.Principal{}, domain.Unauthorized("invalid publication token")
		}
		p.PublishRepoID, err = domain.ParseRepoID(tok.Scopes[0])
		if err != nil || p.PublishRepoID.IsZero() {
			return domain.Principal{}, domain.Unauthorized("invalid publication token")
		}
		p.AuthMethod = "repository_publish"
	} else {
		p.APITokenPermission, err = ParseAPITokenScopes(tok.Scopes)
		if err != nil {
			return domain.Principal{}, domain.Unauthorized("invalid stored API token scopes")
		}
		if strings.HasPrefix(tok.TokenPrefix, workloadTokenPrefix) {
			if tok.ExpiresAt == nil || !tok.ExpiresAt.After(time.Now()) || validateWorkloadScopes(tok.Scopes) != nil {
				return domain.Principal{}, domain.Unauthorized("invalid or expired workload token")
			}
			p.WorkloadTokenExpiresAt = tok.ExpiresAt
		}
	}
	p.APITokenID = tok.ID
	_ = s.store.TouchAPIToken(ctx, tok.ID)
	return p, nil
}

// RecheckAPIToken verifies the same credential and scope without updating
// last-used time. Session and password principals need no token lookup.
func (s *Service) RecheckAPIToken(ctx context.Context, p domain.Principal) error {
	if p.AuthMethod != "token" && p.AuthMethod != "repository_publish" && p.APITokenID.IsZero() {
		return nil
	}
	store, ok := s.store.(interface {
		GetActiveAPITokenByID(context.Context, domain.TokenID, domain.UserID) (domain.APIToken, error)
	})
	if !ok || p.APITokenID.IsZero() {
		return domain.Unauthorized("API token identity unavailable")
	}
	tok, err := store.GetActiveAPITokenByID(ctx, p.APITokenID, p.UserID)
	if err != nil {
		return err
	}
	if p.AuthMethod == "repository_publish" {
		if strings.HasPrefix(tok.TokenPrefix, domain.RepositoryPublishTokenPrefix+"_") && len(tok.Scopes) == 1 {
			id, err := domain.ParseRepoID(tok.Scopes[0])
			if err == nil && !id.IsZero() && id == p.PublishRepoID {
				return nil
			}
		}
	} else if !strings.HasPrefix(tok.TokenPrefix, domain.RepositoryPublishTokenPrefix+"_") {
		scope, err := ParseAPITokenScopes(tok.Scopes)
		if err == nil && scope == p.APITokenPermission {
			return nil
		}
	}
	return domain.Unauthorized("API token scope changed")
}

func permissionSatisfies(held, required domain.Permission) bool {
	rank := map[domain.Permission]int{
		domain.PermRead:  1,
		domain.PermWrite: 2,
		domain.PermAdmin: 3,
	}
	return rank[required] > 0 && rank[held] >= rank[required]
}

// RequireAdmin verifies that the principal is an authenticated platform administrator.
func RequireAdmin(p domain.Principal) error {
	if !p.Authenticated {
		return domain.Unauthorized("authentication required")
	}
	if p.Role != domain.RoleAdmin {
		return domain.Forbidden("admin role required")
	}
	if !APITokenAllows(p, domain.PermAdmin) {
		return domain.Forbidden("API token requires admin scope")
	}
	return nil
}
