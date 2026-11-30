package auth

import (
	"crypto/hmac"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

const distributionPullPrefix = "arkap1."
const DistributionPullTokenTTL = 5 * time.Minute

// DistributionPullScope identifies an anonymous pull at one registry origin.
type DistributionPullScope struct {
	RepositoryID domain.RepoID `json:"repo"`
	Image        string        `json:"image"`
	Origin       string        `json:"aud"`
}

type distributionPullClaims struct {
	DistributionPullScope
	ExpiresAt int64 `json:"exp"`
}

func IsDistributionPullToken(raw string) bool {
	return strings.HasPrefix(raw, distributionPullPrefix)
}

func (s *Service) IssueDistributionPullToken(scope DistributionPullScope, issuedAt time.Time) (string, error) {
	if scope.RepositoryID.IsZero() || scope.Image == "" {
		return "", domain.InvalidInput("invalid distribution pull scope")
	}
	claims, err := json.Marshal(distributionPullClaims{
		DistributionPullScope: scope,
		ExpiresAt:             issuedAt.Add(DistributionPullTokenTTL).Unix(),
	})
	if err != nil {
		return "", err
	}
	payload := distributionPullPrefix + base64.RawURLEncoding.EncodeToString(claims)
	return payload + "." + s.sign(payload), nil
}

// AllowsDistributionPull verifies the token without creating a user principal.
func (s *Service) AllowsDistributionPull(raw string, scope DistributionPullScope) bool {
	payload, signature, ok := strings.Cut(strings.TrimPrefix(raw, distributionPullPrefix), ".")
	if !ok || !IsDistributionPullToken(raw) || !hmac.Equal([]byte(signature), []byte(s.sign(distributionPullPrefix+payload))) {
		return false
	}
	data, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return false
	}
	var claims distributionPullClaims
	return json.Unmarshal(data, &claims) == nil && claims.ExpiresAt > time.Now().Unix() && claims.DistributionPullScope == scope
}
