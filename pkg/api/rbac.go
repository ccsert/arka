package api

import "time"

type Team struct {
	Capabilities   []string  `json:"capabilities,omitempty" maxItems:"6"`
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	Description    string    `json:"description"`
	Role           string    `json:"role" enum:"member,admin"`
	ExternalGroups []string  `json:"externalGroups"`
	MemberCount    int       `json:"memberCount"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

type TeamList struct {
	Items []Team `json:"items"`
	Total int    `json:"total"`
}

type TeamMember struct {
	TeamID      string    `json:"teamId"`
	UserID      string    `json:"userId"`
	Username    string    `json:"username"`
	DisplayName string    `json:"displayName"`
	Email       string    `json:"email"`
	UserRole    string    `json:"userRole" enum:"member,admin"`
	Source      string    `json:"source" enum:"manual,oidc,ldap"`
	CreatedAt   time.Time `json:"createdAt"`
}

type TeamDetail struct {
	Team
	Members []TeamMember `json:"members"`
}

type CreateTeamRequest struct {
	Capabilities   []string `json:"capabilities,omitempty" maxItems:"6"`
	Name           string   `json:"name" minLength:"1" maxLength:"128"`
	Description    string   `json:"description,omitempty" maxLength:"2048"`
	Role           string   `json:"role,omitempty" default:"member" enum:"member,admin"`
	ExternalGroups []string `json:"externalGroups,omitempty" maxItems:"256"`
}

type UpdateTeamRequest struct {
	Capabilities   *[]string `json:"capabilities,omitempty" maxItems:"6"`
	Name           *string   `json:"name,omitempty" minLength:"1" maxLength:"128"`
	Description    *string   `json:"description,omitempty" maxLength:"2048"`
	Role           *string   `json:"role,omitempty" enum:"member,admin"`
	ExternalGroups []string  `json:"externalGroups,omitempty" maxItems:"256"`
}

type LDAPProvider struct {
	ID                 string    `json:"id"`
	Name               string    `json:"name"`
	URL                string    `json:"url"`
	StartTLS           bool      `json:"startTls"`
	InsecureSkipVerify bool      `json:"insecureSkipVerify"`
	BindDN             string    `json:"bindDn"`
	HasBindPassword    bool      `json:"hasBindPassword"`
	UserBaseDN         string    `json:"userBaseDn"`
	UserFilter         string    `json:"userFilter"`
	UsernameAttr       string    `json:"usernameAttr"`
	DisplayNameAttr    string    `json:"displayNameAttr"`
	EmailAttr          string    `json:"emailAttr"`
	GroupBaseDN        string    `json:"groupBaseDn"`
	GroupFilter        string    `json:"groupFilter"`
	GroupNameAttr      string    `json:"groupNameAttr"`
	DefaultRole        string    `json:"defaultRole" enum:"member,admin"`
	AdminGroups        []string  `json:"adminGroups"`
	Enabled            bool      `json:"enabled"`
	CreatedAt          time.Time `json:"createdAt"`
	UpdatedAt          time.Time `json:"updatedAt"`
}

type LDAPProviderList struct {
	Items []LDAPProvider `json:"items"`
	Total int            `json:"total"`
}

type UpsertLDAPProviderRequest struct {
	Name               string   `json:"name" minLength:"1" maxLength:"128"`
	URL                string   `json:"url" minLength:"1" maxLength:"2048"`
	StartTLS           bool     `json:"startTls,omitempty"`
	InsecureSkipVerify bool     `json:"insecureSkipVerify,omitempty"`
	BindDN             string   `json:"bindDn,omitempty" maxLength:"8192"`
	BindPassword       string   `json:"bindPassword,omitempty"`
	UserBaseDN         string   `json:"userBaseDn" minLength:"1" maxLength:"8192"`
	UserFilter         string   `json:"userFilter,omitempty" maxLength:"8192"`
	UsernameAttr       string   `json:"usernameAttr,omitempty" maxLength:"128"`
	DisplayNameAttr    string   `json:"displayNameAttr,omitempty" maxLength:"128"`
	EmailAttr          string   `json:"emailAttr,omitempty" maxLength:"128"`
	GroupBaseDN        string   `json:"groupBaseDn,omitempty" maxLength:"8192"`
	GroupFilter        string   `json:"groupFilter,omitempty" maxLength:"8192"`
	GroupNameAttr      string   `json:"groupNameAttr,omitempty" maxLength:"128"`
	DefaultRole        string   `json:"defaultRole,omitempty" default:"member" enum:"member,admin"`
	AdminGroups        []string `json:"adminGroups,omitempty" maxItems:"256"`
	Enabled            *bool    `json:"enabled,omitempty" default:"true"`
}

type LDAPTestResponse struct {
	Success   bool  `json:"success"`
	LatencyMS int64 `json:"latencyMs"`
}

type GrantBatchTarget struct {
	ImpactRevision string `json:"impactRevision,omitempty" maxLength:"64" doc:"Echo the preview revision to reject changed account coverage"`
	RepoID         string `json:"repoId" format:"uuid"`
	GrantID        string `json:"grantId,omitempty" format:"uuid" doc:"Required on apply when a grant exists"`
	Before         string `json:"before,omitempty" enum:"none,read,write,admin" doc:"Required on apply, from the preview"`
}

type RepositoryGrantBatchRequest struct {
	SelectorID string             `json:"selectorId,omitempty" format:"uuid" doc:"Only for revoking one reviewed selector grant. Omit for ordinary direct assignments."`
	Mode       string             `json:"mode" enum:"preview,apply"`
	UserID     string             `json:"userId,omitempty" format:"uuid"`
	TeamID     string             `json:"teamId,omitempty" format:"uuid"`
	PathPrefix string             `json:"pathPrefix,omitempty" maxLength:"256" doc:"Exact grant prefix. Empty means entire repository."`
	Permission string             `json:"permission" enum:"read,write,admin,none" doc:"Use none to revoke a direct grant"`
	Targets    []GrantBatchTarget `json:"targets" minItems:"1" maxItems:"100"`
}

type GrantDifference struct {
	ActiveAccounts    int    `json:"activeAccounts" doc:"Enabled accounts assigned to the subject"`
	ChangedAccounts   int    `json:"changedAccounts" doc:"Estimated level changes using whole-repository and identical prefixes only"`
	RemainingAccounts int    `json:"remainingAccounts" doc:"Accounts retaining a covering grant after the change"`
	ImpactRevision    string `json:"impactRevision"`
	RepoID            string `json:"repoId"`
	RepoName          string `json:"repoName"`
	GrantID           string `json:"grantId,omitempty"`
	Before            string `json:"before" enum:"none,read,write,admin"`
	After             string `json:"after" enum:"none,read,write,admin"`
}
type RepositoryGrantBatch struct {
	Items      []GrantDifference `json:"items"`
	Total      int               `json:"total"`
	Changed    int               `json:"changed" doc:"Direct assignments differing from the requested permission"`
	PathPrefix string            `json:"pathPrefix"`
}

type UserRepositoryAccessInput struct {
	AssignedOnly bool   `query:"assignedOnly" doc:"Exclude repositories accessible solely through anonymous reads before pagination"`
	ID           string `path:"id" format:"uuid"`
	Query        string `query:"q" maxLength:"256" doc:"Search repository metadata"`
	Path         string `query:"path" maxLength:"2048" doc:"Repository-relative path. Omit for discovery, including scoped grants."`
	Limit        int    `query:"limit" minimum:"1" maximum:"100" default:"20"`
	Offset       int    `query:"offset" minimum:"0" default:"0"`
}

type RepositoryAccessSource struct {
	GrantID    string `json:"grantId,omitempty" format:"uuid"`
	SelectorID string `json:"selectorId,omitempty" format:"uuid"`
	Kind       string `json:"kind" enum:"user,team,platformAdmin,teamAdmin,anonymous"`
	Team       string `json:"team,omitempty"`
	Permission string `json:"permission" enum:"read,write,admin" doc:"Granted level before repository write policy"`
	PathPrefix string `json:"pathPrefix,omitempty"`
	Selector   string `json:"selector,omitempty"`
}

type UserRepositoryAccess struct {
	RepoID   string                   `json:"repoId" format:"uuid"`
	RepoName string                   `json:"repoName"`
	Writable bool                     `json:"writable" doc:"A matching write grant and a writable hosted repository. Discovery may be scoped."`
	Sources  []RepositoryAccessSource `json:"sources" nullable:"false"`
}

type UserRepositoryAccessList struct {
	PublicOnly int64                  `json:"publicOnly" doc:"Repositories matching only through anonymous access, including those excluded by assignedOnly"`
	Items      []UserRepositoryAccess `json:"items" nullable:"false"`
	Total      int                    `json:"total"`
	Disabled   bool                   `json:"disabled"`
}

type AccessReviewInput struct {
	Kind   string `query:"kind" required:"true" enum:"redundant,broad,idle"`
	Days   int    `query:"days" minimum:"1" maximum:"3650" default:"90"`
	Limit  int    `query:"limit" minimum:"1" maximum:"100" default:"20"`
	Offset int    `query:"offset" minimum:"0" default:"0"`
}

type AccessFinding struct {
	SelectorID   string     `json:"selectorId,omitempty" format:"uuid"`
	GrantID      string     `json:"grantId,omitempty" format:"uuid"`
	UserID       string     `json:"userId,omitempty"`
	TeamID       string     `json:"teamId,omitempty"`
	Subject      string     `json:"subject"`
	RepoID       string     `json:"repoId,omitempty"`
	RepoName     string     `json:"repoName,omitempty"`
	Permission   string     `json:"permission,omitempty" enum:"read,write,admin"`
	PathPrefix   string     `json:"pathPrefix,omitempty"`
	Selector     string     `json:"selector,omitempty"`
	Reason       string     `json:"reason" enum:"admin,public,team,direct,broad,idle"`
	LastActivity *time.Time `json:"lastActivity,omitempty" doc:"Most recent retained successful login or API token usage"`
}
type AccessReviewList struct {
	Items []AccessFinding `json:"items" nullable:"false"`
	Total int             `json:"total"`
}
