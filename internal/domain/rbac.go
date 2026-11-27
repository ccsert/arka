package domain

import (
	"database/sql/driver"
	"strings"
	"time"

	"github.com/google/uuid"
)

type TeamID struct{ uuid.UUID }
type LDAPProviderID struct{ uuid.UUID }

func NewTeamID() TeamID                 { return TeamID{uuid.New()} }
func NewLDAPProviderID() LDAPProviderID { return LDAPProviderID{uuid.New()} }
func ParseTeamID(s string) (TeamID, error) {
	id, err := uuid.Parse(s)
	return TeamID{id}, err
}
func ParseLDAPProviderID(s string) (LDAPProviderID, error) {
	id, err := uuid.Parse(s)
	return LDAPProviderID{id}, err
}
func (id TeamID) IsZero() bool                         { return id.UUID == uuid.Nil }
func (id LDAPProviderID) IsZero() bool                 { return id.UUID == uuid.Nil }
func (id *TeamID) Scan(src any) error                  { return scanUUID(&id.UUID, src) }
func (id *LDAPProviderID) Scan(src any) error          { return scanUUID(&id.UUID, src) }
func (id TeamID) Value() (driver.Value, error)         { return id.String(), nil }
func (id LDAPProviderID) Value() (driver.Value, error) { return id.String(), nil }

type Team struct {
	Capabilities         []string
	ID                   TeamID
	Name, Description    string
	Role                 Role
	ExternalGroups       []string
	MemberCount          int
	CreatedAt, UpdatedAt time.Time
}

type TeamMember struct {
	TeamID                       TeamID
	UserID                       UserID
	Username, DisplayName, Email string
	UserRole                     Role
	Source                       string
	CreatedAt                    time.Time
}

type LDAPProvider struct {
	ID                                       LDAPProviderID
	Name, URL                                string
	StartTLS, InsecureSkipVerify             bool
	BindDN, BindPassword                     string
	UserBaseDN, UserFilter                   string
	UsernameAttr, DisplayNameAttr, EmailAttr string
	GroupBaseDN, GroupFilter, GroupNameAttr  string
	DefaultRole                              Role
	AdminGroups                              []string
	Enabled                                  bool
	CreatedAt, UpdatedAt                     time.Time
}

// ExternalGroupsMatch accepts an explicit DN or the CN of its first RDN.
// Two distinct configured DNs do not become equivalent just by sharing a CN.
func ExternalGroupsMatch(configured, groups []string) bool {
	for _, target := range configured {
		target = strings.TrimSpace(target)
		if target == "" {
			continue
		}
		for _, group := range groups {
			group = strings.TrimSpace(group)
			if strings.EqualFold(target, group) ||
				(!strings.Contains(target, "=") && strings.EqualFold(target, firstCommonName(group))) {
				if group != "" {
					return true
				}
			}
		}
	}
	return false
}

func firstCommonName(dn string) string {
	key, value, ok := strings.Cut(dn, "=")
	if !ok || !strings.EqualFold(strings.TrimSpace(key), "cn") {
		return ""
	}
	var name strings.Builder
	for i := 0; i < len(value); i++ {
		switch value[i] {
		case ',', '+':
			return name.String()
		case '\\':
			i++
			if i == len(value) {
				return ""
			}
			if i+1 < len(value) {
				a, aok := hexDigit(value[i])
				b, bok := hexDigit(value[i+1])
				if aok && bok {
					name.WriteByte(a<<4 | b)
					i++
					continue
				}
			}
		}
		name.WriteByte(value[i])
	}
	return name.String()
}

func hexDigit(b byte) (byte, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, true
	default:
		return 0, false
	}
}
