package auth

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/ldapclient"
	"github.com/ccsert/arka/internal/spi"
)

const ldapFederatedPasswordSentinel = "!ldap-federated!"

type LDAPAuthenticator interface {
	Authenticate(context.Context, string, string) (domain.User, error)
}

type LDAPService struct {
	providers spi.LDAPStore
	users     spi.IdentityStore
	teams     spi.TeamStore
}

func NewLDAPService(providers spi.LDAPStore, users spi.IdentityStore, teams spi.TeamStore) *LDAPService {
	return &LDAPService{providers: providers, users: users, teams: teams}
}

func ldapConfig(p domain.LDAPProvider) ldapclient.Config {
	return ldapclient.Config{
		URL: p.URL, StartTLS: p.StartTLS, InsecureSkipVerify: p.InsecureSkipVerify,
		BindDN: p.BindDN, BindPassword: p.BindPassword, UserBaseDN: p.UserBaseDN,
		UserFilter: p.UserFilter, UsernameAttr: p.UsernameAttr, DisplayNameAttr: p.DisplayNameAttr,
		EmailAttr: p.EmailAttr, GroupBaseDN: p.GroupBaseDN, GroupFilter: p.GroupFilter, GroupNameAttr: p.GroupNameAttr,
	}
}

func ValidateLDAPProvider(p domain.LDAPProvider) error {
	if err := ldapclient.ValidateConfig(ldapConfig(p)); err != nil {
		return domain.InvalidInput(err.Error())
	}
	return nil
}

func (s *LDAPService) Authenticate(ctx context.Context, username, password string) (domain.User, error) {
	invalid := domain.Unauthorized("invalid username or password")
	if strings.TrimSpace(username) == "" || password == "" {
		return domain.User{}, invalid
	}
	// Bound the total credential-check time even if several directories are unavailable.
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	providers, err := s.providers.ListLDAPProviders(ctx)
	if err != nil {
		return domain.User{}, err
	}
	slices.SortFunc(providers, func(a, b domain.LDAPProvider) int { return strings.Compare(a.Name, b.Name) })
	for _, provider := range providers {
		if !provider.Enabled {
			continue
		}
		identity, err := ldapclient.Authenticate(ctx, ldapConfig(provider), username, password)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			continue
		}
		user, err := s.ensureUser(ctx, provider, identity)
		if err != nil {
			return domain.User{}, err
		}
		return syncFederatedIdentity(ctx, s.users, s.teams, user, "ldap", identity.Groups)
	}
	return domain.User{}, invalid
}

func (s *LDAPService) ensureUser(ctx context.Context, provider domain.LDAPProvider, identity ldapclient.UserIdentity) (domain.User, error) {
	role := provider.DefaultRole
	if domain.ExternalGroupsMatch(provider.AdminGroups, identity.Groups) {
		role = domain.RoleAdmin
	}
	if role != domain.RoleAdmin {
		role = domain.RoleMember
	}
	displayName := firstNonEmpty(identity.DisplayName, identity.Username)
	user, err := s.users.GetUserByUsername(ctx, identity.Username)
	if domain.IsCode(err, domain.ErrCodeNotFound) {
		created, err := s.users.CreateUser(ctx, domain.User{
			ID: domain.NewUserID(), Username: identity.Username, DisplayName: displayName,
			Email: identity.Email, Role: domain.RoleMember, PasswordHash: ldapFederatedPasswordSentinel,
		})
		if err == nil {
			created.Role = role
			return created, nil
		}
		if !domain.IsCode(err, domain.ErrCodeConflict) {
			return domain.User{}, err
		}
		user, err = s.users.GetUserByUsername(ctx, identity.Username)
		if err != nil {
			return domain.User{}, err
		}
	} else if err != nil {
		return domain.User{}, err
	}
	if user.Disabled || user.PasswordHash != ldapFederatedPasswordSentinel {
		return domain.User{}, domain.Forbidden("LDAP account unavailable")
	}
	user.DisplayName, user.Email, user.Role = displayName, identity.Email, role
	return user, nil
}

func syncFederatedIdentity(ctx context.Context, users spi.IdentityStore, teams spi.TeamStore, user domain.User, source string, groups []string) (domain.User, error) {
	if teams != nil {
		if store, ok := users.(spi.FederatedMembershipStore); ok {
			return store.UpdateFederatedUserAndTeams(ctx, user, source, groups)
		}
	}
	if store, ok := users.(spi.FederatedUserStore); ok {
		var err error
		user, err = store.UpdateFederatedUser(ctx, user)
		if err != nil {
			return domain.User{}, err
		}
	}
	if teams != nil {
		if err := teams.SyncExternalTeamMemberships(ctx, user.ID, source, groups); err != nil {
			return domain.User{}, err
		}
	}
	return user, nil
}

func (s *LDAPService) TestProvider(ctx context.Context, id domain.LDAPProviderID) (time.Duration, error) {
	provider, err := s.providers.GetLDAPProvider(ctx, id)
	if err != nil {
		return 0, err
	}
	start := time.Now()
	if err := ldapclient.TestConnection(ctx, ldapConfig(provider)); err != nil {
		return 0, domain.UpstreamError("LDAP connection or search failed", err)
	}
	return time.Since(start), nil
}
