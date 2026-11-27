package postgres

import (
	"context"
	"errors"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/jackc/pgx/v5"
)

var (
	_ spi.TeamStore                = (*Store)(nil)
	_ spi.RBACGrantStore           = (*Store)(nil)
	_ spi.FederatedUserStore       = (*Store)(nil)
	_ spi.FederatedMembershipStore = (*Store)(nil)
)

const grantColumns = "id, user_id, team_id, repo_id, permission, path_prefix, created_at, selector_id"

func effectiveGrantSubject(user string) string {
	return "(user_id=" + user + " OR team_id IN (SELECT team_id FROM team_members WHERE user_id=" + user + "))"
}

func scanGrant(row pgx.Row) (domain.Grant, error) {
	var g domain.Grant
	err := row.Scan(&g.ID, &g.UserID, &g.TeamID, &g.RepoID, &g.Permission, &g.PathPrefix, &g.CreatedAt, &g.SelectorID)
	return g, err
}

func (s *Store) UpsertGrant(ctx context.Context, grant domain.Grant) (domain.Grant, error) {
	if (grant.UserID == nil) == (grant.TeamID == nil) {
		return domain.Grant{}, domain.InvalidInput("exactly one of userId or teamId is required")
	}
	if grant.ID.IsZero() {
		grant.ID = domain.NewGrantID()
	}
	conflict := "(user_id, repo_id, path_prefix,selector_id) WHERE user_id IS NOT NULL"
	if grant.TeamID != nil {
		conflict = "(team_id, repo_id, path_prefix,selector_id) WHERE team_id IS NOT NULL"
	}
	out, err := scanGrant(s.pool.QueryRow(ctx, `
		INSERT INTO repository_grants (id, user_id, team_id, repo_id, permission, path_prefix,selector_id)
		VALUES ($1, $2, $3, $4, $5, $6,$7)
		ON CONFLICT `+conflict+` DO UPDATE SET permission = EXCLUDED.permission
		RETURNING `+grantColumns, grant.ID, grant.UserID, grant.TeamID, grant.RepoID, grant.Permission, grant.PathPrefix, grant.SelectorID))
	if isForeignKeyViolation(err) {
		return out, domain.NotFound("grant subject or repository not found")
	}
	if err != nil {
		return out, domain.Internal("upsert grant", err)
	}
	return out, nil
}

func (s *Store) ListGrantsByRepo(ctx context.Context, repoID domain.RepoID) ([]domain.Grant, error) {
	return s.listGrants(ctx, "repo_id = $1", repoID)
}

func (s *Store) ListEffectiveUserRepoGrants(ctx context.Context, userID domain.UserID, repoID domain.RepoID) ([]domain.Grant, error) {
	if cache, ok := ctx.Value(grantsCacheKey{}).(*effectiveGrantCache); ok && cache.store == s && cache.user == userID {
		if grants, found := cache.byRepository[repoID]; found {
			return grants, nil
		}
	}
	return s.listGrants(ctx, "repo_id = $1 AND "+effectiveGrantSubject("$2"), repoID, userID)
}

func (s *Store) listGrants(ctx context.Context, predicate string, args ...any) ([]domain.Grant, error) {
	rows, err := s.readQueries(ctx).Query(ctx, "SELECT "+grantColumns+",COALESCE((SELECT expression FROM content_selectors WHERE id=selector_id),'') FROM repository_grants WHERE "+predicate+" ORDER BY created_at, id", args...)
	if err != nil {
		return nil, domain.Internal("list grants", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Grant, error) {
		var g domain.Grant
		err := row.Scan(&g.ID, &g.UserID, &g.TeamID, &g.RepoID, &g.Permission, &g.PathPrefix, &g.CreatedAt, &g.SelectorID, &g.SelectorExpression)
		return g, err
	})
}

func (s *Store) GetUserRepoGrant(ctx context.Context, userID domain.UserID, repoID domain.RepoID) (domain.Grant, bool, error) {
	g, err := scanGrant(s.pool.QueryRow(ctx, "SELECT "+grantColumns+
		" FROM repository_grants WHERE user_id = $1 AND repo_id = $2 AND path_prefix = '' AND selector_id IS NULL", userID, repoID))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Grant{}, false, nil
	}
	if err != nil {
		return domain.Grant{}, false, domain.Internal("get user repo grant", err)
	}
	return g, true, nil
}

func (s *Store) UpdateFederatedUser(ctx context.Context, u domain.User) (domain.User, error) {
	return updateFederatedUser(ctx, s.pool, u)
}

func (s *Store) UpdateFederatedUserAndTeams(ctx context.Context, u domain.User, source string, groups []string) (domain.User, error) {
	var out domain.User
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		out, err = updateFederatedUser(ctx, tx, u)
		if err != nil {
			return err
		}
		return syncExternalTeams(ctx, tx, u.ID, source, groups)
	})
	return out, err
}

type federatedUserQuerier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func updateFederatedUser(ctx context.Context, q federatedUserQuerier, u domain.User) (domain.User, error) {
	err := q.QueryRow(ctx, `
		UPDATE users SET display_name = $2, email = $3, role = $4, updated_at = NOW()
		WHERE id = $1 AND password_hash = $5 AND NOT disabled
		RETURNING created_at, updated_at`, u.ID, u.DisplayName, u.Email, u.Role, u.PasswordHash).
		Scan(&u.CreatedAt, &u.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.User{}, domain.Forbidden("federated account unavailable")
	}
	if err != nil {
		return domain.User{}, domain.Internal("update federated user", err)
	}
	return u, nil
}

type grantsCacheKey struct{}
type effectiveGrantCache struct {
	store        *Store
	user         domain.UserID
	byRepository map[domain.RepoID][]domain.Grant
}

// WithEffectiveRepoGrants gives this directory/search request a single authorization snapshot.
func (s *Store) WithEffectiveRepoGrants(ctx context.Context, user domain.UserID, ids []domain.RepoID) (context.Context, error) {
	grants, err := s.listGrants(ctx, "repo_id=ANY($1::uuid[]) AND "+effectiveGrantSubject("$2"), ids, user)
	if err != nil {
		return ctx, err
	}
	cache := &effectiveGrantCache{s, user, make(map[domain.RepoID][]domain.Grant, len(ids))}
	for _, id := range ids {
		cache.byRepository[id] = nil
	}
	for _, g := range grants {
		cache.byRepository[g.RepoID] = append(cache.byRepository[g.RepoID], g)
	}
	return context.WithValue(ctx, grantsCacheKey{}, cache), nil
}
