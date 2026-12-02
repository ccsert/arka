package auth

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const DefaultWorkloadOIDCTTL = 900

const workloadTokenPrefix = "workload_"

var workloadProviderName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// ValidateWorkloadOIDCProvider checks the complete policy after create or patch.
func ValidateWorkloadOIDCProvider(p domain.WorkloadOIDCProvider) error {
	if !workloadProviderName.MatchString(p.Name) || strings.TrimSpace(p.Audience) == "" || p.PrincipalUserID.IsZero() {
		return domain.InvalidInput("valid provider name, audience, and principal user are required")
	}
	if !validWorkloadOIDCEndpoint(p.IssuerURL, p.IssuerURL) || workloadIssuerHasQuery(p.IssuerURL) ||
		(p.JWKSURL != "" && !validWorkloadOIDCEndpoint(p.IssuerURL, p.JWKSURL)) {
		return domain.InvalidInput("invalid workload OIDC issuer or JWKS URL")
	}
	if p.MaxTTLSeconds < 60 || p.MaxTTLSeconds > 3600 {
		return domain.InvalidInput("workload OIDC maxTtlSeconds must be between 60 and 3600")
	}
	if len(p.SubjectPattern) > 2048 || len(p.ClaimMatches) > 32 {
		return domain.InvalidInput("workload OIDC claim policy is too large")
	}
	concrete := concreteWorkloadPattern(p.SubjectPattern)
	for claim, pattern := range p.ClaimMatches {
		if claim == "" || len(claim) > 128 || len(pattern) > 2048 {
			return domain.InvalidInput("invalid workload OIDC claim assertion")
		}
		concrete = concrete || (!workloadEnvelopeClaim(claim) && concreteWorkloadPattern(pattern))
	}
	if !concrete {
		return domain.InvalidInput("workload OIDC policy requires at least one concrete identity constraint")
	}
	return validateWorkloadScopes(p.Scopes)
}

func workloadEnvelopeClaim(claim string) bool {
	// JSON Pointer assertions may address the same top-level envelope claim.
	if pointer, ok := strings.CutPrefix(claim, "/"); ok {
		claim, _, _ = strings.Cut(pointer, "/")
	}
	switch claim {
	case "iss", "aud", "exp", "nbf", "iat", "jti":
		return true
	default:
		return false
	}
}

func concreteWorkloadPattern(pattern string) bool {
	return strings.ContainsFunc(pattern, func(r rune) bool {
		return r != '*' && r != '?' && !unicode.IsSpace(r)
	})
}

func workloadIssuerHasQuery(raw string) bool {
	u, err := url.Parse(raw)
	return err != nil || u.RawQuery != "" || u.ForceQuery
}

func validateWorkloadScopes(scopes []string) error {
	ceiling, err := ParseAPITokenScopes(scopes)
	if err != nil || (ceiling != domain.PermRead && ceiling != domain.PermWrite) {
		return domain.InvalidInput("workload OIDC scopes must contain read or write")
	}
	return nil
}

type WorkloadOIDCExchange struct {
	Provider   string
	JWT        string
	Scopes     []string
	TTLSeconds *int
}

type WorkloadOIDCCredential struct {
	Token, Username, Provider string
	ExpiresAt                 time.Time
	Scopes                    []string
}

type workloadExchangeAudit struct {
	ProviderID   string    `json:"providerId"`
	ProviderName string    `json:"providerName"`
	Subject      string    `json:"sub"`
	JWTID        string    `json:"jti,omitempty"`
	TokenID      string    `json:"tokenId"`
	Scopes       []string  `json:"scopes"`
	ExpiresAt    time.Time `json:"expiresAt"`
}

func (s *OIDCService) ExchangeWorkloadToken(ctx context.Context, store spi.WorkloadOIDCStore, in WorkloadOIDCExchange) (WorkloadOIDCCredential, error) {
	if store == nil || s.idStore == nil {
		return WorkloadOIDCCredential{}, domain.InvalidState("workload OIDC exchange is unavailable")
	}
	invalid := domain.Unauthorized("workload OIDC credentials did not satisfy provider policy")
	if !workloadProviderName.MatchString(in.Provider) || len(in.JWT) > 64<<10 || strings.Count(in.JWT, ".") != 2 {
		return WorkloadOIDCCredential{}, invalid
	}
	p, err := store.GetWorkloadOIDCProviderByName(ctx, in.Provider)
	if domain.IsCode(err, domain.ErrCodeNotFound) {
		return WorkloadOIDCCredential{}, invalid
	}
	if err != nil {
		return WorkloadOIDCCredential{}, err
	}
	if !p.Enabled || p.Name != in.Provider || ValidateWorkloadOIDCProvider(p) != nil {
		return WorkloadOIDCCredential{}, invalid
	}

	user, err := s.idStore.GetUser(ctx, p.PrincipalUserID)
	if domain.IsCode(err, domain.ErrCodeNotFound) {
		return WorkloadOIDCCredential{}, invalid
	}
	if err != nil {
		return WorkloadOIDCCredential{}, err
	}
	if user.Disabled || user.ID != p.PrincipalUserID {
		return WorkloadOIDCCredential{}, invalid
	}

	doc, err := s.discoverOIDC(ctx, discoveryKey{issuer: p.IssuerURL, jwksURL: p.JWKSURL, workload: true})
	if err != nil {
		return WorkloadOIDCCredential{}, err
	}
	payload, err := s.verifyOIDCJWT(ctx, in.JWT, doc, "RS256", "ES256", "EdDSA")
	if domain.IsCode(err, domain.ErrCodeUnauthorized) {
		return WorkloadOIDCCredential{}, invalid
	}
	if err != nil {
		return WorkloadOIDCCredential{}, err
	}
	subject, jwtID, valid := verifyWorkloadClaims(p, payload, time.Now())
	if !valid {
		return WorkloadOIDCCredential{}, invalid
	}

	scopes := p.Scopes
	if in.Scopes != nil {
		if err := validateWorkloadScopes(in.Scopes); err != nil {
			return WorkloadOIDCCredential{}, err
		}
		for _, requested := range in.Scopes {
			if !slices.Contains(p.Scopes, requested) {
				return WorkloadOIDCCredential{}, domain.Forbidden("requested scope exceeds workload OIDC provider policy")
			}
		}
		scopes = in.Scopes
	}

	ttl := p.MaxTTLSeconds
	if in.TTLSeconds != nil {
		ttl = min(max(*in.TTLSeconds, 60), ttl)
	}
	expires := time.Now().UTC().Truncate(time.Microsecond).Add(time.Duration(ttl) * time.Second)
	plain, prefix, hash, err := GenerateAPIToken()
	if err != nil {
		return WorkloadOIDCCredential{}, domain.Internal("generate workload OIDC token", err)
	}
	token := domain.APIToken{
		ID: domain.NewTokenID(), UserID: p.PrincipalUserID, Name: "workload-oidc:" + p.Name,
		TokenPrefix: workloadTokenPrefix + prefix, TokenHash: hash, Scopes: scopes, ExpiresAt: &expires,
	}
	detail, err := json.Marshal(workloadExchangeAudit{
		ProviderID: p.ID.String(), ProviderName: p.Name, Subject: subject, JWTID: jwtID,
		TokenID: token.ID.String(), Scopes: scopes, ExpiresAt: expires,
	})
	if err != nil {
		return WorkloadOIDCCredential{}, domain.Internal("encode workload OIDC audit", err)
	}
	if err := store.IssueWorkloadOIDCToken(ctx, p, token, domain.AuditEvent{
		Actor: user.Username, Action: domain.WorkloadOIDCExchangeAction, ResourceType: "workload_oidc_provider",
		ResourceID: p.ID.String(), Outcome: "success", Detail: detail, RequestID: RequestIDFrom(ctx),
	}); err != nil {
		return WorkloadOIDCCredential{}, err
	}
	return WorkloadOIDCCredential{Token: plain, Username: user.Username, Provider: p.Name, ExpiresAt: expires, Scopes: scopes}, nil
}

// Read standard claims by exact JSON member name. Struct decoding alone also
// accepts case variants of tags, which are distinct claim names in JWTs.
func verifyWorkloadClaims(p domain.WorkloadOIDCProvider, payload []byte, now time.Time) (subject, jwtID string, valid bool) {
	var values map[string]json.RawMessage
	if json.Unmarshal(payload, &values) != nil {
		return "", "", false
	}
	var claims jwtIdentityClaims
	for _, field := range []struct {
		name     string
		value    any
		optional bool
	}{
		{"sub", &subject, false}, {"iss", &claims.Issuer, false}, {"aud", &claims.Audience, false},
		{"exp", &claims.Expires, false}, {"iat", &claims.IssuedAt, false},
		{"nbf", &claims.NotBefore, true}, {"jti", &jwtID, true},
	} {
		raw, ok := values[field.name]
		if !ok && field.optional {
			continue
		}
		if string(raw) == "null" || json.Unmarshal(raw, field.value) != nil {
			return "", "", false
		}
	}
	if !claims.validIdentity(subject, p.IssuerURL, p.Audience, now) ||
		(p.SubjectPattern != "" && !matchWorkloadPattern(p.SubjectPattern, subject)) {
		return "", "", false
	}
	for key, pattern := range p.ClaimMatches {
		var actual *string
		if json.Unmarshal(workloadClaim(values, key), &actual) != nil || actual == nil || !matchWorkloadPattern(pattern, *actual) {
			return "", "", false
		}
	}
	return subject, jwtID, true
}

// A leading slash denotes a JSON Pointer through claim objects, for example
// /kubernetes.io/serviceaccount/name. Other names refer to top-level claims.
func workloadClaim(values map[string]json.RawMessage, key string) json.RawMessage {
	pointer, nested := strings.CutPrefix(key, "/")
	if !nested {
		return values[key]
	}
	unescape := strings.NewReplacer("~1", "/", "~0", "~")
	var raw json.RawMessage
	for segment := range strings.SplitSeq(pointer, "/") {
		if raw != nil {
			// Decode into a fresh object rather than merging with the parent.
			values = nil
			if json.Unmarshal(raw, &values) != nil {
				return nil
			}
		}
		raw = values[unescape.Replace(segment)]
		if raw == nil {
			return nil
		}
	}
	return raw
}

// Match whole claim values. A star matches any sequence, including slashes,
// and a question mark matches one character. All other characters are literal.
func matchWorkloadPattern(pattern, value string) bool {
	if !strings.ContainsAny(pattern, "*?") {
		return pattern == value
	}
	pattern = strings.NewReplacer(`\*`, ".*", `\?`, ".").Replace(regexp.QuoteMeta(pattern))
	matched, _ := regexp.MatchString("(?s)\\A(?:"+pattern+")\\z", value)
	return matched
}
