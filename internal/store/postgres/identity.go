package postgres

import (
	"context"
	"errors"

	"github.com/ccsert/arka/internal/domain"
	"github.com/jackc/pgx/v5"
)

func (s *Store) CreateUser(ctx context.Context, user domain.User) (domain.User, error) {
	if user.ID.IsZero() {
		user.ID = domain.NewUserID()
	}
	var out domain.User
	var role string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO users (id, username, display_name, email, role, password_hash, disabled)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id, username, display_name, email, role, password_hash, disabled, created_at, updated_at
	`, user.ID, user.Username, user.DisplayName, user.Email, string(user.Role), user.PasswordHash, user.Disabled).Scan(
		&out.ID, &out.Username, &out.DisplayName, &out.Email, &role, &out.PasswordHash, &out.Disabled, &out.CreatedAt, &out.UpdatedAt,
	)
	if isUniqueViolation(err) {
		return domain.User{}, domain.Conflict("username already exists")
	}
	if err != nil {
		return domain.User{}, domain.Internal("create user", err)
	}
	out.Role = domain.Role(role)
	return out, nil
}

func (s *Store) GetUser(ctx context.Context, id domain.UserID) (domain.User, error) {
	var out domain.User
	var role string
	err := s.pool.QueryRow(ctx, `
		SELECT id, username, display_name, email, role, password_hash, disabled, created_at, updated_at
		FROM users WHERE id = $1
	`, id).Scan(
		&out.ID, &out.Username, &out.DisplayName, &out.Email, &role, &out.PasswordHash, &out.Disabled, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.User{}, domain.NotFound("user not found")
	}
	if err != nil {
		return domain.User{}, domain.Internal("get user", err)
	}
	out.Role = domain.Role(role)
	return out, nil
}

func (s *Store) GetUserByUsername(ctx context.Context, username string) (domain.User, error) {
	var out domain.User
	var role string
	err := s.pool.QueryRow(ctx, `
		SELECT id, username, display_name, email, role, password_hash, disabled, created_at, updated_at
		FROM users WHERE username = $1
	`, username).Scan(
		&out.ID, &out.Username, &out.DisplayName, &out.Email, &role, &out.PasswordHash, &out.Disabled, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.User{}, domain.NotFound("user not found")
	}
	if err != nil {
		return domain.User{}, domain.Internal("get user by username", err)
	}
	out.Role = domain.Role(role)
	return out, nil
}

func (s *Store) ListUsers(ctx context.Context) ([]domain.User, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, username, display_name, email, role, password_hash, disabled, created_at, updated_at
		FROM users ORDER BY username ASC
	`)
	if err != nil {
		return nil, domain.Internal("list users", err)
	}
	defer rows.Close()

	var users []domain.User
	for rows.Next() {
		var u domain.User
		var role string
		if err := rows.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &role, &u.PasswordHash, &u.Disabled, &u.CreatedAt, &u.UpdatedAt); err != nil {
			return nil, domain.Internal("scan user", err)
		}
		u.Role = domain.Role(role)
		users = append(users, u)
	}
	return users, rows.Err()
}

func (s *Store) CountUsers(ctx context.Context) (int64, error) {
	var count int64
	if err := s.pool.QueryRow(ctx, "SELECT COUNT(*) FROM users").Scan(&count); err != nil {
		return 0, domain.Internal("count users", err)
	}
	return count, nil
}

func (s *Store) CreateAPIToken(ctx context.Context, token domain.APIToken) (domain.APIToken, error) {
	if token.ID.IsZero() {
		token.ID = domain.NewTokenID()
	}
	if token.Scopes == nil {
		token.Scopes = []string{}
	}
	var out domain.APIToken
	err := s.pool.QueryRow(ctx, `
		INSERT INTO api_tokens (id, user_id, name, token_prefix, token_hash, scopes, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id, user_id, name, token_prefix, token_hash, scopes, expires_at, last_used_at, revoked_at, created_at
	`, token.ID, token.UserID, token.Name, token.TokenPrefix, token.TokenHash, token.Scopes, token.ExpiresAt).Scan(
		&out.ID, &out.UserID, &out.Name, &out.TokenPrefix, &out.TokenHash, &out.Scopes, &out.ExpiresAt, &out.LastUsedAt, &out.RevokedAt, &out.CreatedAt,
	)
	if err != nil {
		return domain.APIToken{}, domain.Internal("create api token", err)
	}
	return out, nil
}

func (s *Store) FindActiveAPITokenByHash(ctx context.Context, hash string) (domain.APIToken, domain.User, error) {
	var tok domain.APIToken
	var usr domain.User
	var role string
	err := s.pool.QueryRow(ctx, `
		SELECT
			t.id, t.user_id, t.name, t.token_prefix, t.token_hash, t.scopes, t.expires_at, t.last_used_at, t.revoked_at, t.created_at,
			u.id, u.username, u.display_name, u.email, u.role, u.password_hash, u.disabled, u.created_at, u.updated_at
		FROM api_tokens t
		JOIN users u ON u.id = t.user_id
		WHERE t.token_hash = $1
		  AND t.revoked_at IS NULL
		  AND (t.expires_at IS NULL OR t.expires_at > NOW())
		  AND u.disabled = FALSE
	`, hash).Scan(
		&tok.ID, &tok.UserID, &tok.Name, &tok.TokenPrefix, &tok.TokenHash, &tok.Scopes, &tok.ExpiresAt, &tok.LastUsedAt, &tok.RevokedAt, &tok.CreatedAt,
		&usr.ID, &usr.Username, &usr.DisplayName, &usr.Email, &role, &usr.PasswordHash, &usr.Disabled, &usr.CreatedAt, &usr.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.APIToken{}, domain.User{}, domain.Unauthorized("invalid or expired token")
	}
	if err != nil {
		return domain.APIToken{}, domain.User{}, domain.Internal("find api token", err)
	}
	usr.Role = domain.Role(role)
	return tok, usr, nil
}

func (s *Store) TouchAPIToken(ctx context.Context, id domain.TokenID) error {
	_, err := s.pool.Exec(ctx, "UPDATE api_tokens SET last_used_at = NOW() WHERE id = $1", id)
	return err
}

func (s *Store) ListUserAPITokens(ctx context.Context, userID domain.UserID) ([]domain.APIToken, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, user_id, name, token_prefix, token_hash, scopes, expires_at, last_used_at, revoked_at, created_at
		FROM api_tokens WHERE user_id = $1 ORDER BY created_at DESC
	`, userID)
	if err != nil {
		return nil, domain.Internal("list api tokens", err)
	}
	defer rows.Close()
	var items []domain.APIToken
	for rows.Next() {
		var t domain.APIToken
		if err := rows.Scan(&t.ID, &t.UserID, &t.Name, &t.TokenPrefix, &t.TokenHash, &t.Scopes, &t.ExpiresAt, &t.LastUsedAt, &t.RevokedAt, &t.CreatedAt); err != nil {
			return nil, domain.Internal("scan api token", err)
		}
		items = append(items, t)
	}
	return items, rows.Err()
}

func (s *Store) RevokeAPIToken(ctx context.Context, id domain.TokenID) error {
	tag, err := s.pool.Exec(ctx, "UPDATE api_tokens SET revoked_at = NOW() WHERE id = $1 AND revoked_at IS NULL", id)
	if err != nil {
		return domain.Internal("revoke api token", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.NotFound("api token not found")
	}
	return nil
}

func (s *Store) UpsertGrant(ctx context.Context, grant domain.Grant) (domain.Grant, error) {
	if grant.ID.IsZero() {
		grant.ID = domain.NewGrantID()
	}
	var out domain.Grant
	var perm string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO repository_grants (id, user_id, repo_id, permission)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (user_id, repo_id) DO UPDATE SET permission = EXCLUDED.permission
		RETURNING id, user_id, repo_id, permission, created_at
	`, grant.ID, grant.UserID, grant.RepoID, string(grant.Permission)).Scan(
		&out.ID, &out.UserID, &out.RepoID, &perm, &out.CreatedAt,
	)
	if err != nil {
		return domain.Grant{}, domain.Internal("upsert grant", err)
	}
	out.Permission = domain.Permission(perm)
	return out, nil
}

func (s *Store) ListGrantsByRepo(ctx context.Context, repoID domain.RepoID) ([]domain.Grant, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, user_id, repo_id, permission, created_at
		FROM repository_grants WHERE repo_id = $1 ORDER BY created_at ASC
	`, repoID)
	if err != nil {
		return nil, domain.Internal("list grants", err)
	}
	defer rows.Close()
	var out []domain.Grant
	for rows.Next() {
		var g domain.Grant
		var perm string
		if err := rows.Scan(&g.ID, &g.UserID, &g.RepoID, &perm, &g.CreatedAt); err != nil {
			return nil, domain.Internal("scan grant", err)
		}
		g.Permission = domain.Permission(perm)
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *Store) GetUserRepoGrant(ctx context.Context, userID domain.UserID, repoID domain.RepoID) (domain.Grant, bool, error) {
	var g domain.Grant
	var perm string
	err := s.pool.QueryRow(ctx, `
		SELECT id, user_id, repo_id, permission, created_at
		FROM repository_grants WHERE user_id = $1 AND repo_id = $2
	`, userID, repoID).Scan(&g.ID, &g.UserID, &g.RepoID, &perm, &g.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Grant{}, false, nil
	}
	if err != nil {
		return domain.Grant{}, false, domain.Internal("get user repo grant", err)
	}
	g.Permission = domain.Permission(perm)
	return g, true, nil
}

func (s *Store) DeleteGrant(ctx context.Context, id domain.GrantID) error {
	tag, err := s.pool.Exec(ctx, "DELETE FROM repository_grants WHERE id = $1", id)
	if err != nil {
		return domain.Internal("delete grant", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.NotFound("grant not found")
	}
	return nil
}
