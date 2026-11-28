package postgres

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/jackc/pgx/v5"
)

const migrationItemColumns = "kind,item_key,status,reason,expression,retry_count,last_attempt_at,source_modified_at"

func migrationFilterKeys(filter spi.MigrationItemFilter) []string {
	if filter.Keys == nil {
		return []string{}
	}
	return filter.Keys
}

func migrationItemStatement(state spi.MigrationCutoverState, i spi.MigrationItem, retry bool) (string, []any) {
	// A retry can update only a still-failed row. Its item identity and scan
	// revision remain unchanged, even if the source item has been removed.
	if retry {
		return `UPDATE migration_reconciliation SET status=$4,reason=$5,expression=$6,
			source_modified_at=$7,last_attempt_at=clock_timestamp(),retry_count=retry_count+1
			WHERE job_id=$1 AND kind=$2 AND item_key=$3 AND status='failed'`,
			[]any{state.Job.ID, i.Kind, i.Key, i.Status, i.Reason, i.Expression, i.SourceModifiedAt}
	}
	return `INSERT INTO migration_reconciliation(job_id,kind,item_key,status,reason,expression,source_modified_at,revision)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
			ON CONFLICT(job_id,kind,item_key) DO UPDATE SET status=$4,reason=$5,expression=$6,source_modified_at=$7,
				revision=$8,last_attempt_at=CASE WHEN $9 OR (migration_reconciliation.status,migration_reconciliation.reason,
				migration_reconciliation.expression,migration_reconciliation.source_modified_at)
				IS DISTINCT FROM ($4,$5,$6,$7) THEN clock_timestamp() ELSE migration_reconciliation.last_attempt_at END`,
		[]any{state.Job.ID, i.Kind, i.Key, i.Status, i.Reason, i.Expression, i.SourceModifiedAt, state.Revision, i.Attempted}
}

func recordMigrationItem(ctx context.Context, tx pgx.Tx, state spi.MigrationCutoverState, i spi.MigrationItem, retry bool) error {
	sql, args := migrationItemStatement(state, i, retry)
	_, err := tx.Exec(ctx, sql, args...)
	if err != nil {
		return domain.Internal("record migration reconciliation item", err)
	}
	return nil
}

func (s *Store) RecordMigrationItems(ctx context.Context, state spi.MigrationCutoverState, items []spi.MigrationItem, retry bool) error {
	if len(items) == 0 {
		return nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.Internal("begin migration reconciliation", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var batch pgx.Batch
	for _, i := range items {
		sql, args := migrationItemStatement(state, i, retry)
		batch.Queue(sql, args...)
	}
	if err := tx.SendBatch(ctx, &batch).Close(); err != nil {
		return domain.Internal("record migration reconciliation batch", err)
	}
	return tx.Commit(ctx)
}

func (s *Store) MarkMissingMigrationAssets(ctx context.Context, state spi.MigrationCutoverState) error {
	_, err := s.pool.Exec(ctx, `UPDATE migration_reconciliation SET status='skipped',
		reason='asset disappeared from source inventory; target extras are checked separately',
		last_attempt_at=clock_timestamp(),revision=$2 WHERE job_id=$1 AND kind='asset' AND revision<>$2
		AND status<>'skipped'`, state.Job.ID, state.Revision)
	if err != nil {
		return domain.Internal("record source inventory removals", err)
	}
	return nil
}

func (s *Store) FailedMigrationKeys(ctx context.Context, id domain.MigrationJobID, filter spi.MigrationItemFilter) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT item_key FROM migration_reconciliation WHERE job_id=$1
		AND status='failed' AND kind='asset' AND ($2='' OR kind=$2)
		AND (cardinality($3::text[])=0 OR item_key=ANY($3)) ORDER BY item_key`, id, filter.Kind, migrationFilterKeys(filter))
	if err != nil {
		return nil, domain.Internal("list selected migration retry items", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (s *Store) MigrationCutoverReport(ctx context.Context, id domain.MigrationJobID, filter spi.MigrationItemFilter) (spi.MigrationCutoverState, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return spi.MigrationCutoverState{}, domain.Internal("begin migration report", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	return readMigrationReport(ctx, tx, id, filter)
}

func (s *Store) MigrationCutoverReadiness(ctx context.Context, id domain.MigrationJobID, sourceWide bool, filter spi.MigrationItemFilter) ([]spi.MigrationCutoverState, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, domain.Internal("begin cutover readiness snapshot", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	ids := []domain.MigrationJobID{id}
	if sourceWide {
		state, err := readMigrationCutover(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		rows, err := tx.Query(ctx, `SELECT c.job_id FROM migration_cutovers c JOIN migration_jobs j ON j.id=c.job_id
			WHERE j.source_id=$1 ORDER BY j.source_repo_name,c.job_id`, state.Job.SourceID)
		if err != nil {
			return nil, domain.Internal("list source cutover jobs", err)
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[domain.MigrationJobID])
		if err != nil {
			return nil, domain.Internal("read source cutover jobs", err)
		}
	}
	states := make([]spi.MigrationCutoverState, 0, len(ids))
	for _, candidate := range ids {
		state, err := readMigrationReport(ctx, tx, candidate, filter)
		if err != nil {
			return nil, err
		}
		states = append(states, state)
	}
	return states, nil
}

func readMigrationReport(ctx context.Context, tx pgx.Tx, id domain.MigrationJobID, filter spi.MigrationItemFilter) (spi.MigrationCutoverState, error) {
	out, err := readMigrationCutover(ctx, tx, id)
	if err != nil {
		return out, err
	}
	if filter.Repository != "" && filter.Repository != out.Job.SourceRepoName {
		return out, domain.InvalidInput("repository must equal the migration source repository")
	}
	if out.VerifiedAt != nil {
		evidence, err := migrationTargetEvidence(ctx, tx, out.Job.TargetRepoID, true)
		if err != nil {
			return out, err
		}
		if err := tx.QueryRow(ctx, "SELECT target_evidence IS DISTINCT FROM $2 FROM migration_cutovers WHERE job_id=$1", id, evidence).Scan(&out.Drifted); err != nil {
			return out, domain.Internal("compare migration target evidence", err)
		}
	}
	rows, err := tx.Query(ctx, `SELECT kind,status,count(*) FROM migration_reconciliation WHERE job_id=$1 GROUP BY kind,status ORDER BY kind,status`, id)
	if err != nil {
		return out, domain.Internal("count migration entities", err)
	}
	out.Counts, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (item spi.MigrationItemCount, err error) {
		err = row.Scan(&item.Kind, &item.Status, &item.Count)
		return
	})
	if err != nil {
		return out, domain.Internal("read migration entity counts", err)
	}
	const where = ` FROM migration_reconciliation WHERE job_id=$1 AND ($2='' OR kind=$2)
		AND ($3='' OR status=$3 OR ($3='attention' AND status IN ('blocked','failed','manual_required')))
		AND (cardinality($4::text[])=0 OR item_key=ANY($4))`
	args := []any{id, filter.Kind, filter.Status, migrationFilterKeys(filter)}
	if err := tx.QueryRow(ctx, "SELECT count(*)"+where, args...).Scan(&out.Total); err != nil {
		return out, domain.Internal("count migration report", err)
	}
	rows, err = tx.Query(ctx, "SELECT "+migrationItemColumns+where+
		` ORDER BY CASE status WHEN 'blocked' THEN 0 WHEN 'failed' THEN 1 WHEN 'manual_required' THEN 2 ELSE 3 END,
		 kind,item_key LIMIT $5 OFFSET $6`, append(args, filter.Limit, filter.Offset)...)
	if err != nil {
		return out, domain.Internal("list migration report", err)
	}
	out.Items, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (i spi.MigrationItem, err error) {
		err = row.Scan(&i.Kind, &i.Key, &i.Status, &i.Reason, &i.Expression, &i.RetryCount, &i.LastAttemptAt, &i.SourceModifiedAt)
		return
	})
	if err != nil {
		return out, domain.Internal("scan migration report", err)
	}
	return out, nil
}
