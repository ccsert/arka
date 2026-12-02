package postgres

import (
	"context"
	"errors"

	"github.com/ccsert/arka/internal/domain"
	"github.com/jackc/pgx/v5"
)

func (s *Store) CreateMigrationSource(ctx context.Context, src domain.MigrationSource) (domain.MigrationSource, error) {
	if src.ID.IsZero() {
		src.ID = domain.NewMigrationSourceID()
	}
	var out domain.MigrationSource
	err := s.pool.QueryRow(ctx, `
		INSERT INTO migration_sources (id, name, driver, base_url, username, password, bearer_token, config)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb)
		RETURNING id, name, driver, base_url, username, password, bearer_token, config, created_at, updated_at
	`, src.ID, src.Name, src.Driver, src.BaseURL, s.seal(migrationUsername, src.ID.String(), src.Username), s.seal(migrationPassword, src.ID.String(), src.Password), s.seal(migrationToken, src.ID.String(), src.BearerToken), s.seal(migrationConfig, src.ID.String(), string(ensureJSON(src.Config)))).Scan(
		&out.ID, &out.Name, &out.Driver, &out.BaseURL, &out.Username, &out.Password, &out.BearerToken, &out.Config, &out.CreatedAt, &out.UpdatedAt,
	)
	if isUniqueViolation(err) {
		return domain.MigrationSource{}, domain.Conflict("migration source name already exists")
	}
	if err != nil {
		return domain.MigrationSource{}, domain.Internal("create migration source", err)
	}
	return s.decodeSource(out)
}

func (s *Store) GetMigrationSource(ctx context.Context, id domain.MigrationSourceID) (domain.MigrationSource, error) {
	var out domain.MigrationSource
	err := s.pool.QueryRow(ctx, `
		SELECT id, name, driver, base_url, username, password, bearer_token, config, created_at, updated_at
		FROM migration_sources WHERE id = $1
	`, id).Scan(
		&out.ID, &out.Name, &out.Driver, &out.BaseURL, &out.Username, &out.Password, &out.BearerToken, &out.Config, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.MigrationSource{}, domain.NotFound("migration source not found")
	}
	if err != nil {
		return domain.MigrationSource{}, domain.Internal("get migration source", err)
	}
	return s.decodeSource(out)
}

func (s *Store) ListMigrationSources(ctx context.Context) ([]domain.MigrationSource, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, name, driver, base_url, username, password, bearer_token, config, created_at, updated_at
		FROM migration_sources ORDER BY name ASC
	`)
	if err != nil {
		return nil, domain.Internal("list migration sources", err)
	}
	defer rows.Close()
	var items []domain.MigrationSource
	for rows.Next() {
		var m domain.MigrationSource
		if err := rows.Scan(&m.ID, &m.Name, &m.Driver, &m.BaseURL, &m.Username, &m.Password, &m.BearerToken, &m.Config, &m.CreatedAt, &m.UpdatedAt); err != nil {
			return nil, domain.Internal("scan migration source", err)
		}
		m, err = s.decodeSource(m)
		if err != nil {
			return nil, err
		}
		items = append(items, m)
	}
	return items, rows.Err()
}

func (s *Store) decodeSource(v domain.MigrationSource) (domain.MigrationSource, error) {
	id := v.ID.String()
	if err := s.reveal(migrationUsername, id, &v.Username); err != nil {
		return domain.MigrationSource{}, err
	}
	if err := s.reveal(migrationPassword, id, &v.Password); err != nil {
		return domain.MigrationSource{}, err
	}
	if err := s.reveal(migrationToken, id, &v.BearerToken); err != nil {
		return domain.MigrationSource{}, err
	}
	var err error
	v.Config, err = s.revealJSON(migrationConfig, id, v.Config)
	return v, err
}
func (s *Store) DeleteMigrationSource(ctx context.Context, id domain.MigrationSourceID) error {
	tag, err := s.pool.Exec(ctx, "DELETE FROM migration_sources WHERE id = $1", id)
	if err != nil {
		return domain.Internal("delete migration source", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.NotFound("migration source not found")
	}
	return nil
}

func (s *Store) CreateMigrationJob(ctx context.Context, job domain.MigrationJob) (domain.MigrationJob, error) {
	return createMigrationJob(ctx, s.pool, job)
}

func createMigrationJob(ctx context.Context, db rowQuerier, job domain.MigrationJob) (domain.MigrationJob, error) {
	if job.ID.IsZero() {
		job.ID = domain.NewMigrationJobID()
	}
	if job.Status == "" {
		job.Status = domain.MigrationStatusPending
	}
	var out domain.MigrationJob
	var status string
	err := db.QueryRow(ctx, `
		INSERT INTO migration_jobs (id, source_id, source_repo_name, target_repo_id, status, dry_run, continuation_token)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id, source_id, source_repo_name, target_repo_id, status, dry_run, continuation_token,
		          total_discovered, imported_count, skipped_count, failed_count, bytes_transferred,
		          last_error, started_at, completed_at, created_at, updated_at
	`, job.ID, job.SourceID, job.SourceRepoName, job.TargetRepoID, string(job.Status), job.DryRun, job.ContinuationToken).Scan(
		&out.ID, &out.SourceID, &out.SourceRepoName, &out.TargetRepoID, &status, &out.DryRun, &out.ContinuationToken,
		&out.TotalDiscovered, &out.ImportedCount, &out.SkippedCount, &out.FailedCount, &out.BytesTransferred,
		&out.LastError, &out.StartedAt, &out.CompletedAt, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		return domain.MigrationJob{}, domain.Internal("create migration job", err)
	}
	out.Status = domain.MigrationJobStatus(status)
	return out, nil
}

func (s *Store) GetMigrationJob(ctx context.Context, id domain.MigrationJobID) (domain.MigrationJob, error) {
	var out domain.MigrationJob
	var status string
	err := s.pool.QueryRow(ctx, `
		SELECT id, source_id, source_repo_name, target_repo_id, status, dry_run, continuation_token,
		       total_discovered, imported_count, skipped_count, failed_count, bytes_transferred,
		       last_error, started_at, completed_at, created_at, updated_at
		FROM migration_jobs WHERE id = $1
	`, id).Scan(
		&out.ID, &out.SourceID, &out.SourceRepoName, &out.TargetRepoID, &status, &out.DryRun, &out.ContinuationToken,
		&out.TotalDiscovered, &out.ImportedCount, &out.SkippedCount, &out.FailedCount, &out.BytesTransferred,
		&out.LastError, &out.StartedAt, &out.CompletedAt, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.MigrationJob{}, domain.NotFound("migration job not found")
	}
	if err != nil {
		return domain.MigrationJob{}, domain.Internal("get migration job", err)
	}
	out.Status = domain.MigrationJobStatus(status)
	return out, nil
}

func (s *Store) ListMigrationJobs(ctx context.Context, limit int) ([]domain.MigrationJob, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, source_id, source_repo_name, target_repo_id, status, dry_run, continuation_token,
		       total_discovered, imported_count, skipped_count, failed_count, bytes_transferred,
		       last_error, started_at, completed_at, created_at, updated_at
		FROM migration_jobs ORDER BY created_at DESC LIMIT $1
	`, limit)
	if err != nil {
		return nil, domain.Internal("list migration jobs", err)
	}
	defer rows.Close()
	var items []domain.MigrationJob
	for rows.Next() {
		var j domain.MigrationJob
		var status string
		if err := rows.Scan(
			&j.ID, &j.SourceID, &j.SourceRepoName, &j.TargetRepoID, &status, &j.DryRun, &j.ContinuationToken,
			&j.TotalDiscovered, &j.ImportedCount, &j.SkippedCount, &j.FailedCount, &j.BytesTransferred,
			&j.LastError, &j.StartedAt, &j.CompletedAt, &j.CreatedAt, &j.UpdatedAt,
		); err != nil {
			return nil, domain.Internal("scan migration job", err)
		}
		j.Status = domain.MigrationJobStatus(status)
		items = append(items, j)
	}
	return items, rows.Err()
}

func (s *Store) UpdateMigrationJob(ctx context.Context, job domain.MigrationJob) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE migration_jobs
		SET status = $2,
		    continuation_token = $3,
		    total_discovered = $4,
		    imported_count = $5,
		    skipped_count = $6,
		    failed_count = $7,
		    bytes_transferred = $8,
		    last_error = $9,
		    started_at = $10,
		    completed_at = $11,
		    updated_at = NOW()
		WHERE id = $1
	`, job.ID, string(job.Status), job.ContinuationToken, job.TotalDiscovered, job.ImportedCount,
		job.SkippedCount, job.FailedCount, job.BytesTransferred, job.LastError, job.StartedAt, job.CompletedAt)
	if err != nil {
		return domain.Internal("update migration job", err)
	}
	return nil
}

func (s *Store) QueueMigrationJob(ctx context.Context, migration domain.MigrationJob, job domain.AsyncJob, resume bool) (domain.MigrationJob, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.MigrationJob{}, domain.Internal("begin migration job enqueue", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if resume {
		var status string
		var failures int64
		if err := tx.QueryRow(ctx, `SELECT status, failed_count FROM migration_jobs WHERE id = $1 FOR UPDATE`, migration.ID).Scan(&status, &failures); err != nil {
			return domain.MigrationJob{}, domain.Internal("lock migration job for resume", err)
		}
		legacyPartial := status == string(domain.MigrationStatusCompleted) && failures > 0
		if status != string(domain.MigrationStatusFailed) && status != string(domain.MigrationStatusCanceled) && !legacyPartial {
			return domain.MigrationJob{}, domain.InvalidState("migration job cannot be resumed")
		}
		var active bool
		err := tx.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM async_jobs WHERE kind = 'migration_sync' AND status IN ('queued', 'running')
				AND payload->>'migrationJobId' = $1)`, migration.ID.String()).Scan(&active)
		if err != nil {
			return domain.MigrationJob{}, domain.Internal("check active migration jobs", err)
		}
		if active {
			return domain.MigrationJob{}, domain.Conflict("migration job is already queued or running")
		}
		err = tx.QueryRow(ctx, `UPDATE migration_jobs SET status = 'pending', last_error = '', completed_at = NULL,
			continuation_token = $2, failed_count = $3, updated_at = NOW() WHERE id = $1 RETURNING updated_at`,
			migration.ID, migration.ContinuationToken, migration.FailedCount).Scan(&migration.UpdatedAt)
		if err != nil {
			return domain.MigrationJob{}, domain.Internal("reset migration job", err)
		}
	} else {
		migration, err = createMigrationJob(ctx, tx, migration)
		if err != nil {
			return domain.MigrationJob{}, err
		}
	}
	if _, err := enqueueAsyncJob(ctx, tx, job); err != nil {
		return domain.MigrationJob{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.MigrationJob{}, domain.Internal("commit migration job enqueue", err)
	}
	return migration, nil
}

// AssetDigestsByPath reads only the fields needed to decide whether an import can be skipped.
func (s *Store) AssetDigestsByPath(ctx context.Context, repo domain.RepoID, paths []string) (map[string]domain.Asset, error) {
	rows, err := s.pool.Query(ctx, `SELECT path,size_bytes,sha256,sha1,md5 FROM assets WHERE repo_id=$1 AND path=ANY($2::text[])`, repo, paths)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[string]domain.Asset)
	for rows.Next() {
		var a domain.Asset
		if err := rows.Scan(&a.Path, &a.SizeBytes, &a.SHA256, &a.SHA1, &a.MD5); err != nil {
			return nil, err
		}
		result[a.Path] = a
	}
	return result, rows.Err()
}
