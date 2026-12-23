package spi

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
)

type TeamStore interface {
	CreateTeam(context.Context, domain.Team) (domain.Team, error)
	GetTeam(context.Context, domain.TeamID) (domain.Team, error)
	GetTeamByName(context.Context, string) (domain.Team, error)
	ListTeams(context.Context) ([]domain.Team, error)
	UpdateTeam(context.Context, domain.Team) (domain.Team, error)
	DeleteTeam(context.Context, domain.TeamID) error
	ListTeamMembers(context.Context, domain.TeamID) ([]domain.TeamMember, error)
	AddTeamMember(context.Context, domain.TeamID, domain.UserID, string) error
	RemoveTeamMember(context.Context, domain.TeamID, domain.UserID) error
	ListUserTeams(context.Context, domain.UserID) ([]domain.Team, error)
	SyncExternalTeamMemberships(context.Context, domain.UserID, string, []string) error
}

type RBACGrantStore interface {
	ListEffectiveUserRepoGrants(context.Context, domain.UserID, domain.RepoID) ([]domain.Grant, error)
}

type LDAPStore interface {
	UpsertLDAPProvider(context.Context, domain.LDAPProvider) (domain.LDAPProvider, error)
	GetLDAPProvider(context.Context, domain.LDAPProviderID) (domain.LDAPProvider, error)
	GetLDAPProviderByName(context.Context, string) (domain.LDAPProvider, error)
	ListLDAPProviders(context.Context) ([]domain.LDAPProvider, error)
	DeleteLDAPProvider(context.Context, domain.LDAPProviderID) error
}

type FederatedUserStore interface {
	UpdateFederatedUser(context.Context, domain.User) (domain.User, error)
}

// FederatedMembershipStore commits profile, role and external team changes together.
type FederatedMembershipStore interface {
	UpdateFederatedUserAndTeams(context.Context, domain.User, string, []string) (domain.User, error)
}

type GrantBatchStore interface {
	ReviewRepositoryGrants(context.Context, domain.GrantBatch, bool) ([]domain.GrantReview, error)
}
