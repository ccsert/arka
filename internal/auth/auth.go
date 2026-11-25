package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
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

// Service provides single-format session tokens, API tokens, Basic Auth (Nexus compatible), and fail-closed RBAC.
type Service struct {
	store      spi.IdentityStore
	signingKey []byte
	tokenTTL   time.Duration
}

func NewService(store spi.IdentityStore, signingKey string, tokenTTL time.Duration) *Service {
	if tokenTTL <= 0 {
		tokenTTL = 24 * time.Hour
	}
	return &Service{
		store:      store,
		signingKey: []byte(signingKey),
		tokenTTL:   tokenTTL,
	}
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

type sessionClaims struct {
	UserID   string `json:"uid"`
	Username string `json:"sub"`
	Role     string `json:"role"`
	Exp      int64  `json:"exp"`
}

// IssueSessionToken mints a single canonical v1 signed token ("arka1.<payload>.<sig>").
func (s *Service) IssueSessionToken(u domain.User) (string, time.Time, error) {
	exp := time.Now().UTC().Add(s.tokenTTL)
	payload, err := json.Marshal(sessionClaims{
		UserID:   u.ID.String(),
		Username: u.Username,
		Role:     string(u.Role),
		Exp:      exp.Unix(),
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

// Login authenticates a local user by username and password.
func (s *Service) Login(ctx context.Context, username, password string) (domain.User, string, time.Time, error) {
	u, err := s.store.GetUserByUsername(ctx, strings.TrimSpace(username))
	if err != nil {
		return domain.User{}, "", time.Time{}, domain.Unauthorized("invalid username or password")
	}
	if u.Disabled || !VerifyPassword(u.PasswordHash, password) {
		return domain.User{}, "", time.Time{}, domain.Unauthorized("invalid username or password")
	}
	tok, exp, err := s.IssueSessionToken(u)
	if err != nil {
		return domain.User{}, "", time.Time{}, domain.Internal("issue token", err)
	}
	return u, tok, exp, nil
}

// AuthenticateRequest resolves Bearer tokens, Basic Auth, and native repository API tokens.
func (s *Service) AuthenticateRequest(ctx context.Context, r *http.Request) (domain.Principal, error) {
	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	if authz == "" {
		if strings.HasPrefix(r.URL.Path, "/repository/") {
			if apiKey := strings.TrimSpace(r.Header.Get("X-NuGet-ApiKey")); apiKey != "" {
				if !strings.HasPrefix(apiKey, "arkat_") {
					return domain.Principal{}, domain.Unauthorized("invalid API key")
				}
				return s.authenticateAPIToken(ctx, apiKey)
			}
		}
		return domain.AnonymousPrincipal(), nil
	}
	// Some repository protocols send the API token directly as the header value.
	if strings.HasPrefix(r.URL.Path, "/repository/") && strings.HasPrefix(authz, "arkat_") {
		return s.authenticateAPIToken(ctx, authz)
	}
	if strings.HasPrefix(authz, "Bearer ") {
		raw := strings.TrimSpace(strings.TrimPrefix(authz, "Bearer "))
		if strings.HasPrefix(raw, "arkat_") {
			return s.authenticateAPIToken(ctx, raw)
		}
		return s.ParseSessionToken(raw)
	}
	if strings.HasPrefix(authz, "Basic ") {
		user, pass, ok := r.BasicAuth()
		if !ok {
			return domain.Principal{}, domain.Unauthorized("malformed basic authorization header")
		}
		// Allow using an API token as the Basic password (standard CI / Maven settings.xml ergonomics).
		if strings.HasPrefix(pass, "arkat_") {
			return s.authenticateAPIToken(ctx, pass)
		}
		u, err := s.store.GetUserByUsername(ctx, user)
		if err != nil || u.Disabled || !VerifyPassword(u.PasswordHash, pass) {
			return domain.Principal{}, domain.Unauthorized("invalid basic credentials")
		}
		return domain.Principal{
			UserID:        u.ID,
			Username:      u.Username,
			Role:          u.Role,
			Authenticated: true,
			AuthMethod:    "basic",
		}, nil
	}
	return domain.Principal{}, domain.Unauthorized("unsupported authorization scheme")
}

func (s *Service) authenticateAPIToken(ctx context.Context, raw string) (domain.Principal, error) {
	tok, user, err := s.store.FindActiveAPITokenByHash(ctx, HashAPIToken(raw))
	if err != nil {
		return domain.Principal{}, err
	}
	_ = s.store.TouchAPIToken(ctx, tok.ID)
	return domain.Principal{
		UserID:        user.ID,
		Username:      user.Username,
		Role:          user.Role,
		Authenticated: true,
		AuthMethod:    "token",
	}, nil
}

// AuthorizeRepository enforces fail-closed RBAC on repository operations.
func (s *Service) AuthorizeRepository(ctx context.Context, p domain.Principal, repo domain.Repository, perm domain.Permission) error {
	if !repo.Online {
		return domain.InvalidState(fmt.Sprintf("repository %q is offline", repo.Name))
	}
	if p.Authenticated && p.Role == domain.RoleAdmin {
		return nil
	}
	if perm == domain.PermRead && repo.AnonymousRead {
		return nil
	}
	if !p.Authenticated {
		return domain.Unauthorized("authentication required")
	}
	grant, ok, err := s.store.GetUserRepoGrant(ctx, p.UserID, repo.ID)
	if err != nil {
		return err
	}
	if !ok {
		return domain.Forbidden("insufficient repository permission")
	}
	if permissionSatisfies(grant.Permission, perm) {
		return nil
	}
	return domain.Forbidden("insufficient repository permission")
}

func permissionSatisfies(held, required domain.Permission) bool {
	rank := map[domain.Permission]int{
		domain.PermRead:  1,
		domain.PermWrite: 2,
		domain.PermAdmin: 3,
	}
	return rank[held] >= rank[required]
}

// RequireAdmin verifies that the principal is an authenticated platform administrator.
func RequireAdmin(p domain.Principal) error {
	if !p.Authenticated {
		return domain.Unauthorized("authentication required")
	}
	if p.Role != domain.RoleAdmin {
		return domain.Forbidden("admin role required")
	}
	return nil
}
