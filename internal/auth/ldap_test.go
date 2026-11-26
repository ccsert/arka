package auth

import (
	"context"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/ldapclient"
	"github.com/ccsert/arka/internal/spi"
)

type ldapExistingUserStore struct {
	spi.IdentityStore
	user domain.User
}

func (s ldapExistingUserStore) GetUserByUsername(context.Context, string) (domain.User, error) {
	return s.user, nil
}

func TestLDAPRejectsExistingLocalOIDCAndDisabledAccounts(t *testing.T) {
	for _, user := range []domain.User{
		{Username: "admin", Role: domain.RoleAdmin, PasswordHash: "local-password-hash"},
		{Username: "admin", Role: domain.RoleAdmin, PasswordHash: oidcFederatedPasswordSentinel},
		{Username: "admin", Disabled: true, PasswordHash: ldapFederatedPasswordSentinel},
	} {
		svc := NewLDAPService(nil, ldapExistingUserStore{user: user}, nil)
		if _, err := svc.ensureUser(context.Background(), domain.LDAPProvider{}, ldapclient.UserIdentity{Username: "admin"}); !domain.IsCode(err, domain.ErrCodeForbidden) {
			t.Fatalf("existing account was accepted: %v", err)
		}
	}
}
