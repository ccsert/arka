package postgres

import (
	"context"
	"errors"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var _ spi.WorkloadOIDCStore = (*Store)(nil)

const workloadOIDCColumns = `id, name, issuer_url, audience, jwks_url, subject_pattern, claim_matches,
	principal_user_id, scopes, max_ttl_seconds, enabled, created_at, updated_at, revision`

func scanWorkloadOIDCProvider(row pgx.Row) (domain.WorkloadOIDCProvider, error) {
	var p domain.WorkloadOIDCProvider
	err := row.Scan(&p.ID, &p.Name, &p.IssuerURL, &p.Audience, &p.JWKSURL, &p.SubjectPattern, &p.ClaimMatches,
		&p.PrincipalUserID, &p.Scopes, &p.MaxTTLSeconds, &p.Enabled, &p.CreatedAt, &p.UpdatedAt, &p.Revision)
	return p, err
}

func workloadOIDCStoreError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.NotFound("workload OIDC provider not found")
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return domain.Conflict("workload OIDC provider name already exists")
		case "23503":
			return domain.InvalidInput("workload OIDC principal user does not exist")
		}
	}
	return domain.Internal("access workload OIDC providers", err)
}

func (s *Store) ListWorkloadOIDCProviders(ctx context.Context) ([]domain.WorkloadOIDCProvider, error) {
	rows, err := s.pool.Query(ctx, "SELECT "+workloadOIDCColumns+" FROM workload_oidc_providers ORDER BY name")
	if err != nil {
		return nil, workloadOIDCStoreError(err)
	}
	defer rows.Close()
	items := make([]domain.WorkloadOIDCProvider, 0)
	for rows.Next() {
		p, err := scanWorkloadOIDCProvider(rows)
		if err != nil {
			return nil, workloadOIDCStoreError(err)
		}
		items = append(items, p)
	}
	return items, workloadOIDCStoreError(rows.Err())
}

func (s *Store) CreateWorkloadOIDCProvider(ctx context.Context, p domain.WorkloadOIDCProvider) (domain.WorkloadOIDCProvider, error) {
	out, err := scanWorkloadOIDCProvider(s.pool.QueryRow(ctx, `
		INSERT INTO workload_oidc_providers (id, name, issuer_url, audience, jwks_url, subject_pattern,
			claim_matches, principal_user_id, scopes, max_ttl_seconds, enabled)
		VALUES ($1,$2,$3,$4,$5,$6,COALESCE($7::jsonb,'{}'::jsonb),$8,$9,$10,$11)
		RETURNING `+workloadOIDCColumns,
		p.ID, p.Name, p.IssuerURL, p.Audience, p.JWKSURL, p.SubjectPattern, p.ClaimMatches,
		p.PrincipalUserID, p.Scopes, p.MaxTTLSeconds, p.Enabled))
	return out, workloadOIDCStoreError(err)
}

func (s *Store) GetWorkloadOIDCProvider(ctx context.Context, id domain.WorkloadOIDCProviderID) (domain.WorkloadOIDCProvider, error) {
	p, err := scanWorkloadOIDCProvider(s.pool.QueryRow(ctx, "SELECT "+workloadOIDCColumns+" FROM workload_oidc_providers WHERE id=$1", id))
	return p, workloadOIDCStoreError(err)
}

func (s *Store) GetWorkloadOIDCProviderByName(ctx context.Context, name string) (domain.WorkloadOIDCProvider, error) {
	p, err := scanWorkloadOIDCProvider(s.pool.QueryRow(ctx, "SELECT "+workloadOIDCColumns+" FROM workload_oidc_providers WHERE name=$1", name))
	return p, workloadOIDCStoreError(err)
}

func (s *Store) UpdateWorkloadOIDCProvider(ctx context.Context, p domain.WorkloadOIDCProvider) (domain.WorkloadOIDCProvider, error) {
	out, err := scanWorkloadOIDCProvider(s.pool.QueryRow(ctx, `
		UPDATE workload_oidc_providers SET name=$2, issuer_url=$3, audience=$4, jwks_url=$5, subject_pattern=$6,
			claim_matches=COALESCE($7::jsonb,'{}'::jsonb), principal_user_id=$8, scopes=$9, max_ttl_seconds=$10, enabled=$11,
			updated_at=statement_timestamp(), revision=revision+1
		WHERE id=$1 AND revision=$12 RETURNING `+workloadOIDCColumns,
		p.ID, p.Name, p.IssuerURL, p.Audience, p.JWKSURL, p.SubjectPattern, p.ClaimMatches,
		p.PrincipalUserID, p.Scopes, p.MaxTTLSeconds, p.Enabled, p.Revision))
	if errors.Is(err, pgx.ErrNoRows) {
		return out, domain.Conflict("workload OIDC provider changed during update")
	}
	return out, workloadOIDCStoreError(err)
}

func (s *Store) DeleteWorkloadOIDCProvider(ctx context.Context, id domain.WorkloadOIDCProviderID) error {
	result, err := s.pool.Exec(ctx, "DELETE FROM workload_oidc_providers WHERE id=$1", id)
	if err == nil && result.RowsAffected() == 0 {
		err = pgx.ErrNoRows
	}
	return workloadOIDCStoreError(err)
}

func (s *Store) IssueWorkloadOIDCToken(ctx context.Context, provider domain.WorkloadOIDCProvider, token domain.APIToken, audit domain.AuditEvent) error {
	// Serialize issuance against account disables and provider policy changes.
	// Lock the user first to agree with the foreign key's cascade on user deletion.
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var active bool
		if err := tx.QueryRow(ctx, "SELECT NOT disabled FROM users WHERE id=$1 FOR SHARE", token.UserID).Scan(&active); err != nil {
			return err
		}
		if !active {
			return pgx.ErrNoRows
		}
		if err := tx.QueryRow(ctx, `SELECT enabled FROM workload_oidc_providers
			WHERE id=$1 AND principal_user_id=$2 AND revision=$3 FOR SHARE`, provider.ID, token.UserID, provider.Revision).Scan(&active); err != nil {
			return err
		}
		if !active {
			return pgx.ErrNoRows
		}
		token.WorkloadProviderID = &provider.ID
		if _, err := createAPIToken(ctx, tx, token); err != nil {
			return err
		}
		if err := insertAuditEvent(ctx, tx, audit); err != nil {
			return err
		}
		// Remove expired credentials in bounded batches without waiting on
		// rows being revoked or removed by another exchange or provider delete.
		_, err := tx.Exec(ctx, `
			WITH expired AS (
				SELECT id FROM api_tokens
				WHERE workload_provider_id IS NOT NULL AND expires_at <= NOW()
				ORDER BY expires_at LIMIT 128 FOR UPDATE SKIP LOCKED
			)
			DELETE FROM api_tokens t USING expired WHERE t.id=expired.id
		`)
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Unauthorized("workload OIDC policy or principal is unavailable")
	}
	if _, ok := domain.AsError(err); err != nil && !ok {
		return domain.Internal("issue workload OIDC token", err)
	}
	return err
}
