package postgres

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/jackc/pgx/v5"
)

var _ spi.MigrationCutoverStore = (*Store)(nil)

func (s *Store) QueueMigrationCutover(ctx context.Context, job domain.MigrationJob, task *domain.AsyncJob, opts spi.MigrationCutoverOptions) (domain.MigrationJob, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return job, domain.Internal("begin cutover enqueue", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	revision := int64(1)
	if opts.Mode == "initial" {
		job, err = createMigrationJob(ctx, tx, job)
		if err != nil {
			return job, err
		}
		_, err = tx.Exec(ctx, "INSERT INTO migration_cutovers (job_id,target_repo_id,mode) VALUES ($1,$2,'sync')", job.ID, job.TargetRepoID)
		if isUniqueViolation(err) {
			return job, domain.Conflict("the target already has a cutover migration")
		}
	} else {
		var active bool
		if err := tx.QueryRow(ctx, "SELECT status IN ('pending','running') FROM migration_jobs WHERE id=$1 FOR UPDATE", job.ID).Scan(&active); err != nil {
			return job, domain.Internal("lock cutover migration", err)
		}
		if active && task != nil {
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM async_jobs WHERE kind='migration_sync'
				AND status IN ('queued','running') AND payload->>'migrationJobId'=$1)`, job.ID.String()).Scan(&active); err != nil {
				return job, domain.Internal("check queued cutover migration", err)
			}
		}
		if active {
			return job, domain.Conflict("the cutover migration is already running or queued")
		}
		state, err := readMigrationCutover(ctx, tx, job.ID)
		if err != nil {
			return job, err
		}
		revision = state.Revision + 1
		if opts.Since != nil && (state.Watermark == nil || !state.Watermark.Equal(*opts.Since)) {
			return job, domain.Conflict("since must equal the saved migration watermark")
		}
		if opts.Filter.Repository != "" && opts.Filter.Repository != job.SourceRepoName {
			return job, domain.InvalidInput("repository must equal the migration source repository")
		}
		if opts.Mode == "retry" {
			var found bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM migration_reconciliation WHERE job_id=$1
				AND status='failed' AND ($2='' OR kind=$2) AND (cardinality($3::text[])=0 OR item_key=ANY($3)))`,
				job.ID, opts.Filter.Kind, migrationFilterKeys(opts.Filter)).Scan(&found); err != nil {
				return job, domain.Internal("find failed migration items", err)
			}
			if !found {
				return job, domain.InvalidState("no failed migration items match the filter")
			}
		}
		filter, err := json.Marshal(opts.Filter)
		if err != nil {
			return job, domain.Internal("encode migration filter", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE migration_cutovers SET mode=$2,retry_filter=$3,
			revision=revision+1,scheduled_at=clock_timestamp(),verified_at=NULL,target_evidence=NULL WHERE job_id=$1`,
			job.ID, opts.Mode, filter); err != nil {
			return job, domain.Internal("schedule migration pass", err)
		}
		err = tx.QueryRow(ctx, `UPDATE migration_jobs SET status='pending',last_error='',continuation_token='',
			started_at=NULL,completed_at=NULL,total_discovered=0,imported_count=0,skipped_count=0,failed_count=0,bytes_transferred=0,
			updated_at=now() WHERE id=$1 RETURNING updated_at`, job.ID).Scan(&job.UpdatedAt)
	}
	if err != nil {
		return job, domain.Internal("schedule migration cutover", err)
	}
	if task != nil {
		queued := *task
		queued.Payload, err = json.Marshal(spi.MigrationJobPayload{MigrationJobID: job.ID, CutoverRevision: revision})
		if err != nil {
			return job, domain.Internal("encode cutover job revision", err)
		}
		if _, err := enqueueAsyncJob(ctx, tx, queued); err != nil {
			return job, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return job, domain.Internal("commit migration cutover enqueue", err)
	}
	job.Status = domain.MigrationStatusPending
	job.LastError, job.ContinuationToken = "", ""
	job.StartedAt, job.CompletedAt = nil, nil
	job.TotalDiscovered, job.ImportedCount, job.SkippedCount, job.FailedCount, job.BytesTransferred = 0, 0, 0, 0, 0
	return job, nil
}

func readMigrationCutover(ctx context.Context, db rowQuerier, id domain.MigrationJobID) (spi.MigrationCutoverState, error) {
	var state spi.MigrationCutoverState
	var retry []byte
	state.Job.ID = id
	err := db.QueryRow(ctx, `SELECT c.revision,c.mode,c.scheduled_at,c.watermark,c.verified_at,c.retry_filter,r.name,c.governance_evidence,c.desired_write_policy,
		j.source_id,j.source_repo_name,j.target_repo_id,j.status,j.last_error,j.dry_run
		FROM migration_cutovers c JOIN migration_jobs j ON j.id=c.job_id JOIN repositories r ON r.id=c.target_repo_id WHERE c.job_id=$1`, id).
		Scan(&state.Revision, &state.Mode, &state.ScheduledAt, &state.Watermark, &state.VerifiedAt, &retry, &state.TargetName, &state.GovernanceEvidence, &state.WritePolicy,
			&state.Job.SourceID, &state.Job.SourceRepoName, &state.Job.TargetRepoID, &state.Job.Status, &state.Job.LastError, &state.Job.DryRun)
	if errors.Is(err, pgx.ErrNoRows) {
		return state, domain.NotFound("cutover migration not found")
	}
	if err != nil {
		return state, domain.Internal("read migration cutover", err)
	}
	if err := json.Unmarshal(retry, &state.Retry); err != nil {
		return state, domain.Internal("decode migration filter", err)
	}
	return state, nil
}

func (s *Store) MigrationCutover(ctx context.Context, id domain.MigrationJobID) (spi.MigrationCutoverState, error) {
	return readMigrationCutover(ctx, s.pool, id)
}

func (s *Store) FinishMigrationCutover(ctx context.Context, state spi.MigrationCutoverState, scanned bool, evidence *string) error {
	j := state.Job
	tag, err := s.pool.Exec(ctx, `WITH finished AS (
		UPDATE migration_cutovers SET mode='', watermark=CASE WHEN $3 THEN scheduled_at ELSE watermark END,
			verified_at=CASE WHEN $4::text IS NULL THEN NULL ELSE clock_timestamp() END,target_evidence=$4,
			governance_evidence=$12,desired_write_policy=$13
		WHERE job_id=$1 AND revision=$2 AND mode<>'' RETURNING job_id
	)
	UPDATE migration_jobs SET status=$5,continuation_token='',total_discovered=$6,imported_count=$7,skipped_count=$8,
		failed_count=$9,bytes_transferred=$10,last_error=$11,completed_at=clock_timestamp(),updated_at=now()
	WHERE id IN (SELECT job_id FROM finished)`, j.ID, state.Revision, scanned, evidence, j.Status, j.TotalDiscovered, j.ImportedCount,
		j.SkippedCount, j.FailedCount, j.BytesTransferred, j.LastError, state.GovernanceEvidence, state.WritePolicy)
	if err != nil {
		return domain.Internal("finish migration cutover", err)
	}
	if tag.RowsAffected() != 1 {
		return domain.Conflict("cutover migration pass was superseded")
	}
	return nil
}
