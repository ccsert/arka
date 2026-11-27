package api

import "time"

type RoutingRuleInput struct {
	Name        string   `json:"name" minLength:"1" maxLength:"128"`
	Description string   `json:"description,omitempty" maxLength:"1024"`
	Mode        string   `json:"mode" enum:"allow,block"`
	Matchers    []string `json:"matchers" minItems:"1" maxItems:"128"`
}
type RoutingRule struct {
	RoutingRuleInput
	ID        string    `json:"id" format:"uuid"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}
type RoutingRuleList struct {
	Items []RoutingRule `json:"items"`
	Total int           `json:"total"`
}
type RoutingRuleDraft struct {
	Mode     string   `json:"mode" enum:"allow,block"`
	Matchers []string `json:"matchers" minItems:"1" maxItems:"128"`
}

type RoutingRuleTestRequest struct {
	RuleID string            `json:"ruleId,omitempty" format:"uuid"`
	Draft  *RoutingRuleDraft `json:"draft,omitempty"`
	Path   string            `json:"path" maxLength:"8192"`
}
type RoutingRuleTestResult struct {
	Path    string `json:"normalizedPath"`
	Allowed bool   `json:"allowed"`
	Matched bool   `json:"matched"`
	Matcher string `json:"matcher,omitempty"`
}
type ProxyPolicy struct {
	OutboundBlocked          bool     `json:"outboundBlocked,omitempty"`
	OutboundProxyMode        string   `json:"outboundProxyMode,omitempty" enum:"inherit,repo,direct"`
	AllowedRedirectHosts     []string `json:"allowedRedirectHosts,omitempty" maxItems:"64"`
	MinimumReleaseAgeMinutes int      `json:"minimumReleaseAgeMinutes,omitempty" minimum:"0" maximum:"5256000"`
	RemoteIndexPath          string   `json:"remoteIndexPath,omitempty" maxLength:"2048"`
}

// Omitted fields preserve their current value when patching a repository.
type ProxyPolicyPatch struct {
	OutboundBlocked          *bool     `json:"outboundBlocked,omitempty"`
	OutboundProxyMode        *string   `json:"outboundProxyMode,omitempty" enum:"inherit,repo,direct"`
	AllowedRedirectHosts     *[]string `json:"allowedRedirectHosts,omitempty" maxItems:"64"`
	MinimumReleaseAgeMinutes *int      `json:"minimumReleaseAgeMinutes,omitempty" minimum:"0" maximum:"5256000"`
	RemoteIndexPath          *string   `json:"remoteIndexPath,omitempty" maxLength:"2048"`
}
type OutboundProxyConfig struct {
	URL         string   `json:"url" maxLength:"2048"`
	Username    string   `json:"username,omitempty" maxLength:"255"`
	BypassHosts []string `json:"bypassHosts,omitempty" maxItems:"64"`
}
type UpdateOutboundProxyRequest struct {
	OutboundProxyConfig
	Password *string `json:"password,omitempty" writeOnly:"true" maxLength:"1024" doc:"Omit to retain the current password. An empty string removes it."`
}
type OutboundProxy struct {
	OutboundProxyConfig
	HasPassword     bool `json:"hasPassword"`
	RepositoryCount int  `json:"repositoryCount"`
}

type ContentSelectorInput struct {
	Name        string `json:"name" minLength:"1" maxLength:"128"`
	Description string `json:"description,omitempty" maxLength:"1024"`
	Expression  string `json:"expression" minLength:"1" maxLength:"8192"`
}
type ContentSelector struct {
	ContentSelectorInput
	ID        string    `json:"id" format:"uuid"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}
type ContentSelectorList struct {
	Items []ContentSelector `json:"items"`
	Total int               `json:"total"`
}
type SelectorPreviewRequest struct {
	RepositoryID string `json:"repositoryId" format:"uuid"`
	Expression   string `json:"expression,omitempty" maxLength:"8192"`
	SelectorID   string `json:"selectorId,omitempty" format:"uuid"`
}
type SelectorPreviewAsset struct {
	ID   string `json:"id"`
	Path string `json:"path"`
}
type SelectorPreview struct {
	Items      []SelectorPreviewAsset `json:"items"`
	Total      int                    `json:"total"`
	TotalExact bool                   `json:"totalExact"`
	Scanned    int                    `json:"scanned"`
	Truncated  bool                   `json:"truncated"`
}
