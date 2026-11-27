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
}
type ProxyPolicyPatch struct {
	OutboundBlocked          *bool
	OutboundProxyMode        *string
	AllowedRedirectHosts     *[]string
	MinimumReleaseAgeMinutes *int
	RemoteIndexPath          *string
}
type SystemProxy struct {
	URL, Username, Password string
	BypassHosts             []string
}

type ContentSelector struct {
	ID                            SelectorID
	Name, Description, Expression string
	CreatedAt, UpdatedAt          time.Time
}
type SelectorAsset struct {
	ID   AssetID
	Path string
}

const (
	CapAuditRead      = "audit:read"
	CapScanRead       = "security:scan:read"
	CapWaiverManage   = "security:waiver:manage"
	CapRoutingManage  = "routing:manage"
	CapSelectorManage = "selector:manage"
	CapRepoAdmin      = "repo:admin"
)

func PlatformCapabilities() []string {
	return []string{CapAuditRead, CapRepoAdmin, CapRoutingManage, CapScanRead, CapWaiverManage, CapSelectorManage}
}

func (p ProxyPolicyPatch) Apply(v *ProxyPolicy) {
	if p.OutboundBlocked != nil {
		v.OutboundBlocked = *p.OutboundBlocked
	}
	if p.OutboundProxyMode != nil {
		v.OutboundProxyMode = *p.OutboundProxyMode
	}
	if p.AllowedRedirectHosts != nil {
		v.AllowedRedirectHosts = *p.AllowedRedirectHosts
	}
	if p.MinimumReleaseAgeMinutes != nil {
		v.MinimumReleaseAgeMinutes = *p.MinimumReleaseAgeMinutes
	}
	if p.RemoteIndexPath != nil {
		v.RemoteIndexPath = *p.RemoteIndexPath
	}
}
