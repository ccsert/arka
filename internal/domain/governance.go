package domain

import "time"

type RoutingRule struct {
	ID                      RoutingRuleID
	Name, Description, Mode string
	Matchers                []string
	CreatedAt, UpdatedAt    time.Time
}
type ProxyPolicy struct {
	OutboundBlocked          bool
	OutboundProxyMode        string
	AllowedRedirectHosts     []string
	MinimumReleaseAgeMinutes int
	RemoteIndexPath          string
	TrustedCAPEM             string
}
type SystemProxy struct {
	URL, Username, Password string
	BypassHosts             []string
}
