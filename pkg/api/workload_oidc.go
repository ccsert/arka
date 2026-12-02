package api

import "time"

type WorkloadOIDCProvider struct {
	ID              string            `json:"id" format:"uuid"`
	Name            string            `json:"name"`
	IssuerURL       string            `json:"issuerUrl"`
	Audience        string            `json:"audience"`
	JWKSURL         string            `json:"jwksUrl,omitempty"`
	SubjectPattern  string            `json:"subjectPattern,omitempty"`
	ClaimMatches    map[string]string `json:"claimMatches"`
	PrincipalUserID string            `json:"principalUserId" format:"uuid"`
	Scopes          []string          `json:"scopes"`
	MaxTTLSeconds   int               `json:"maxTtlSeconds"`
	Enabled         bool              `json:"enabled"`
	CreatedAt       time.Time         `json:"createdAt"`
	UpdatedAt       time.Time         `json:"updatedAt"`
}

type WorkloadOIDCProviderList struct {
	Items []WorkloadOIDCProvider `json:"items"`
	Total int                    `json:"total"`
}

type CreateWorkloadOIDCProviderRequest struct {
	Name            string            `json:"name" minLength:"1" maxLength:"128"`
	IssuerURL       string            `json:"issuerUrl" minLength:"1" maxLength:"2048"`
	Audience        string            `json:"audience" minLength:"1" maxLength:"2048"`
	JWKSURL         string            `json:"jwksUrl,omitempty" maxLength:"2048" doc:"Optional JWKS endpoint override"`
	SubjectPattern  string            `json:"subjectPattern,omitempty" maxLength:"2048" doc:"Whole subject match. Asterisk matches any sequence and question mark matches one character. The subject or at least one non-envelope claim pattern must contain a non-wildcard, non-whitespace character."`
	ClaimMatches    map[string]string `json:"claimMatches,omitempty" maxProperties:"32" doc:"All configured string claims must match. Use a JSON Pointer for nested claims. Uses the same pattern syntax as subjectPattern. The iss, aud, exp, nbf, iat, and jti claims do not count toward the required identity constraint."`
	PrincipalUserID string            `json:"principalUserId" format:"uuid"`
	Scopes          []string          `json:"scopes" minItems:"1" maxItems:"2" uniqueItems:"true" enum:"read,write"`
	MaxTTLSeconds   *int              `json:"maxTtlSeconds,omitempty" minimum:"60" maximum:"3600" doc:"Maximum credential lifetime in seconds. Defaults to 900."`
	Enabled         *bool             `json:"enabled,omitempty" doc:"Defaults to true."`
}

type UpdateWorkloadOIDCProviderRequest struct {
	Name            *string            `json:"name,omitempty" minLength:"1" maxLength:"128"`
	IssuerURL       *string            `json:"issuerUrl,omitempty" minLength:"1" maxLength:"2048"`
	Audience        *string            `json:"audience,omitempty" minLength:"1" maxLength:"2048"`
	JWKSURL         *string            `json:"jwksUrl,omitempty" maxLength:"2048" doc:"An empty string restores OIDC discovery."`
	SubjectPattern  *string            `json:"subjectPattern,omitempty" maxLength:"2048" doc:"An empty string clears the subject constraint. The resulting policy must contain a concrete subject or non-envelope claim constraint."`
	ClaimMatches    *map[string]string `json:"claimMatches,omitempty" maxProperties:"32" doc:"Replaces all claim assertions. An empty object clears them."`
	PrincipalUserID *string            `json:"principalUserId,omitempty" format:"uuid"`
	Scopes          []string           `json:"scopes,omitempty" minItems:"1" maxItems:"2" uniqueItems:"true" enum:"read,write"`
	MaxTTLSeconds   *int               `json:"maxTtlSeconds,omitempty" minimum:"60" maximum:"3600"`
	Enabled         *bool              `json:"enabled,omitempty"`
}

type ExchangeWorkloadOIDCTokenRequest struct {
	Provider   string   `json:"provider" minLength:"1" maxLength:"128" doc:"Exact workload provider name."`
	JWT        string   `json:"jwt" minLength:"1" maxLength:"65536" writeOnly:"true"`
	Scopes     []string `json:"scopes" required:"false" minItems:"1" maxItems:"2" uniqueItems:"true" enum:"read,write" doc:"Defaults to the provider's scopes."`
	TTLSeconds *int     `json:"ttlSeconds,omitempty" doc:"Defaults to the provider's maximum. Clamped to 60 seconds and the provider's maximum."`
}

type ExchangeWorkloadOIDCTokenResponse struct {
	Token     string    `json:"token"`
	TokenType string    `json:"tokenType" enum:"Bearer"`
	ExpiresAt time.Time `json:"expiresAt"`
	Scopes    []string  `json:"scopes"`
	Username  string    `json:"username"`
	Provider  string    `json:"provider"`
}
