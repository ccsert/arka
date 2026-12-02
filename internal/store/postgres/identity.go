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
	err := s.readQueries(ctx).QueryRow(ctx, `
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

func (s *Store) UpdateUser(ctx context.Context, user domain.User) (domain.User, error) {
	var out domain.User
	var role string
	err := s.pool.QueryRow(ctx, `
		UPDATE users
		SET display_name = $2,
		    email = $3,
		    role = $4,
		    password_hash = $5,
		    disabled = $6,
		    updated_at = NOW()
		WHERE id = $1
		RETURNING id, username, display_name, email, role, password_hash, disabled, created_at, updated_at
	`, user.ID, user.DisplayName, user.Email, string(user.Role), user.PasswordHash, user.Disabled).Scan(
		&out.ID, &out.Username, &out.DisplayName, &out.Email, &role, &out.PasswordHash, &out.Disabled, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.User{}, domain.NotFound("user not found")
	}
	if err != nil {
		return domain.User{}, domain.Internal("update user", err)
	}
	out.Role = domain.Role(role)
	return out, nil
}

func (s *Store) CreateAPIToken(ctx context.Context, token domain.APIToken) (domain.APIToken, error) {
	if token.ID.IsZero() {
		token.ID = domain.NewTokenID()
	}
	if token.Scopes == nil {
		token.Scopes = []string{}
	}
	return createAPIToken(ctx, s.pool, token)
}

func createAPIToken(ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, token domain.APIToken) (domain.APIToken, error) {
	var out domain.APIToken
	err := db.QueryRow(ctx, `
		INSERT INTO api_tokens (id, user_id, name, token_prefix, token_hash, scopes, expires_at, workload_provider_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING id, user_id, name, token_prefix, token_hash, scopes, expires_at, last_used_at, revoked_at, created_at, workload_provider_id
	`, token.ID, token.UserID, token.Name, token.TokenPrefix, token.TokenHash, token.Scopes, token.ExpiresAt, token.WorkloadProviderID).Scan(
		&out.ID, &out.UserID, &out.Name, &out.TokenPrefix, &out.TokenHash, &out.Scopes, &out.ExpiresAt, &out.LastUsedAt, &out.RevokedAt, &out.CreatedAt, &out.WorkloadProviderID,
	)
	if err != nil {
		return domain.APIToken{}, domain.Internal("create api token", err)
	}
	return out, nil
}

const activeTokenProvider = `AND (
		    (t.workload_provider_id IS NULL AND NOT starts_with(t.token_prefix, 'workload_'))
		    OR EXISTS (
		        SELECT 1 FROM workload_oidc_providers p
		        WHERE p.id=t.workload_provider_id AND p.enabled AND p.principal_user_id=t.user_id
		          AND t.expires_at IS NOT NULL
		          AND (p.tokens_revoked_at IS NULL OR t.created_at > p.tokens_revoked_at)
		    )
		  )`

func (s *Store) FindActiveAPITokenByHash(ctx context.Context, hash string) (domain.APIToken, domain.User, error) {
	var tok domain.APIToken
	var usr domain.User
	var role string
	err := s.pool.QueryRow(ctx, `
		SELECT
			t.id, t.user_id, t.name, t.token_prefix, t.token_hash, t.scopes, t.expires_at, t.last_used_at, t.revoked_at, t.created_at, t.workload_provider_id,
			u.id, u.username, u.display_name, u.email, u.role, u.password_hash, u.disabled, u.created_at, u.updated_at
		FROM api_tokens t
		JOIN users u ON u.id = t.user_id
		WHERE t.token_hash = $1
		  AND t.revoked_at IS NULL
		  AND (t.expires_at IS NULL OR t.expires_at > NOW())
		  AND u.disabled = FALSE
		  `+activeTokenProvider+`
	`, hash).Scan(
		&tok.ID, &tok.UserID, &tok.Name, &tok.TokenPrefix, &tok.TokenHash, &tok.Scopes, &tok.ExpiresAt, &tok.LastUsedAt, &tok.RevokedAt, &tok.CreatedAt, &tok.WorkloadProviderID,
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

func (s *Store) GetActiveAPITokenByID(ctx context.Context, id domain.TokenID, user domain.UserID) (domain.APIToken, error) {
	token := domain.APIToken{ID: id, UserID: user}
	err := s.readQueries(ctx).QueryRow(ctx, `
		SELECT t.token_prefix, t.scopes, t.workload_provider_id FROM api_tokens t JOIN users u ON u.id=t.user_id
		WHERE t.id=$1 AND t.user_id=$2 AND t.revoked_at IS NULL
		  AND (t.expires_at IS NULL OR t.expires_at > statement_timestamp()) AND NOT u.disabled
		  `+activeTokenProvider+`
	`, id, user).Scan(&token.TokenPrefix, &token.Scopes, &token.WorkloadProviderID)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.APIToken{}, domain.Unauthorized("invalid or expired token")
	}
	if err != nil {
		return domain.APIToken{}, domain.Internal("recheck API token", err)
	}
	return token, nil
}

func (s *Store) TouchAPIToken(ctx context.Context, id domain.TokenID) error {
	_, err := s.pool.Exec(ctx, "UPDATE api_tokens SET last_used_at = NOW() WHERE id = $1 AND (last_used_at IS NULL OR last_used_at <= NOW() - INTERVAL '1 minute')", id)
	return err
}

func (s *Store) ListUserAPITokens(ctx context.Context, userID domain.UserID) ([]domain.APIToken, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, user_id, name, token_prefix, token_hash, scopes, expires_at, last_used_at, revoked_at, created_at
		FROM api_tokens WHERE user_id = $1 AND workload_provider_id IS NULL ORDER BY created_at DESC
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

func (s *Store) DeleteGrant(ctx context.Context, repoID domain.RepoID, id domain.GrantID) error {
	tag, err := s.pool.Exec(ctx, "DELETE FROM repository_grants WHERE id = $1 AND repo_id = $2", id, repoID)
	if err != nil {
		return domain.Internal("delete grant", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.NotFound("grant not found")
	}
	return nil
}
