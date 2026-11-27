package postgres

import (
	"context"
	"errors"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/jackc/pgx/v5"
)

var _ spi.LDAPStore = (*Store)(nil)

const ldapColumns = `id, name, url, start_tls, insecure_skip_verify, bind_dn, bind_password,
	user_base_dn, user_filter, username_attr, display_name_attr, email_attr, group_base_dn, group_filter,
	group_name_attr, default_role, admin_groups, enabled, created_at, updated_at`

func (s *Store) scanLDAP(row pgx.Row) (domain.LDAPProvider, error) {
	var p domain.LDAPProvider
	err := row.Scan(&p.ID, &p.Name, &p.URL, &p.StartTLS, &p.InsecureSkipVerify, &p.BindDN, &p.BindPassword,
		&p.UserBaseDN, &p.UserFilter, &p.UsernameAttr, &p.DisplayNameAttr, &p.EmailAttr, &p.GroupBaseDN,
		&p.GroupFilter, &p.GroupNameAttr, &p.DefaultRole, &p.AdminGroups, &p.Enabled, &p.CreatedAt, &p.UpdatedAt)
	if err == nil {
		err = s.reveal(ldapPassword, p.Name, &p.BindPassword)
	}
	return p, err
}

func (s *Store) UpsertLDAPProvider(ctx context.Context, p domain.LDAPProvider) (domain.LDAPProvider, error) {
	if p.ID.IsZero() {
		p.ID = domain.NewLDAPProviderID()
	}
	out, err := s.scanLDAP(s.pool.QueryRow(ctx, "INSERT INTO ldap_providers ("+ldapColumns+`)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,COALESCE($17::text[],'{}'),$18,NOW(),NOW())
		ON CONFLICT (name) DO UPDATE SET url=EXCLUDED.url, start_tls=EXCLUDED.start_tls,
		insecure_skip_verify=EXCLUDED.insecure_skip_verify, bind_dn=EXCLUDED.bind_dn,
		bind_password=COALESCE(NULLIF(EXCLUDED.bind_password,''),ldap_providers.bind_password),
		user_base_dn=EXCLUDED.user_base_dn, user_filter=EXCLUDED.user_filter, username_attr=EXCLUDED.username_attr,
		display_name_attr=EXCLUDED.display_name_attr, email_attr=EXCLUDED.email_attr, group_base_dn=EXCLUDED.group_base_dn,
		group_filter=EXCLUDED.group_filter, group_name_attr=EXCLUDED.group_name_attr, default_role=EXCLUDED.default_role,
		admin_groups=EXCLUDED.admin_groups, enabled=EXCLUDED.enabled, updated_at=NOW()
		RETURNING `+ldapColumns, p.ID, p.Name, p.URL, p.StartTLS, p.InsecureSkipVerify, p.BindDN, s.seal(ldapPassword, p.Name, p.BindPassword),
		p.UserBaseDN, p.UserFilter, p.UsernameAttr, p.DisplayNameAttr, p.EmailAttr, p.GroupBaseDN, p.GroupFilter,
		p.GroupNameAttr, p.DefaultRole, p.AdminGroups, p.Enabled))
	if err != nil {
		return out, domain.Internal("save LDAP provider", err)
	}
	return out, nil
}

func (s *Store) GetLDAPProvider(ctx context.Context, id domain.LDAPProviderID) (domain.LDAPProvider, error) {
	return s.getLDAP(ctx, "id", id)
}

func (s *Store) GetLDAPProviderByName(ctx context.Context, name string) (domain.LDAPProvider, error) {
	return s.getLDAP(ctx, "name", name)
}

func (s *Store) getLDAP(ctx context.Context, field string, value any) (domain.LDAPProvider, error) {
	out, err := s.scanLDAP(s.pool.QueryRow(ctx, "SELECT "+ldapColumns+" FROM ldap_providers WHERE "+field+" = $1", value))
	if errors.Is(err, pgx.ErrNoRows) {
		return out, domain.NotFound("LDAP provider not found")
	}
	if err != nil {
		return out, domain.Internal("get LDAP provider", err)
	}
	return out, nil
}

func (s *Store) ListLDAPProviders(ctx context.Context) ([]domain.LDAPProvider, error) {
	rows, err := s.pool.Query(ctx, "SELECT "+ldapColumns+" FROM ldap_providers ORDER BY name")
	if err != nil {
		return nil, domain.Internal("list LDAP providers", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.LDAPProvider, error) { return s.scanLDAP(row) })
}

func (s *Store) DeleteLDAPProvider(ctx context.Context, id domain.LDAPProviderID) error {
	tag, err := s.pool.Exec(ctx, "DELETE FROM ldap_providers WHERE id = $1", id)
	if err != nil {
		return domain.Internal("delete LDAP provider", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.NotFound("LDAP provider not found")
	}
	return nil
}
