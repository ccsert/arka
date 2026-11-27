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
