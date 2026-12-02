package domain

import "time"

type WorkloadOIDCProvider struct {
	ID              WorkloadOIDCProviderID
	Name            string
	IssuerURL       string
	Audience        string
	JWKSURL         string
	SubjectPattern  string
	ClaimMatches    map[string]string
	PrincipalUserID UserID
	Scopes          []string
	MaxTTLSeconds   int
	Enabled         bool
	CreatedAt       time.Time
	UpdatedAt       time.Time
	Revision        int64
}

const WorkloadOIDCExchangeAction = "auth.workload_oidc.exchange"
