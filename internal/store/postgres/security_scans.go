package postgres

import (
	"context"
	"errors"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var _ spi.SecurityStore = (*Store)(nil)

func securityRowError(action string, err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.NotFound("security record not found")
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return domain.Conflict("security record already exists")
		case "23503":
			return domain.NotFound("security record parent no longer exists")
		}
	}
	if err != nil {
		return domain.Internal(action, err)
	}
	return nil
}

const policyColumns = "id, repo_id, scan_on_publish, quarantine_enabled, block_severity, block_unscanned, require_signature, scanner_driver, created_at, updated_at"

func readSecurityPolicy(row pgx.Row) (v domain.SecurityPolicy, err error) {
	err = row.Scan(&v.ID, &v.RepoID, &v.ScanOnPublish, &v.QuarantineEnabled, &v.BlockSeverity, &v.BlockUnscanned, &v.RequireSignature, &v.ScannerDriver, &v.CreatedAt, &v.UpdatedAt)
	return v, securityRowError("read security policy", err)
}

func (s *Store) GetSecurityPolicyByRepo(ctx context.Context, id domain.RepoID) (domain.SecurityPolicy, error) {
	return readSecurityPolicy(s.pool.QueryRow(ctx, "SELECT "+policyColumns+" FROM security_policies WHERE repo_id=$1", id))
}

func (s *Store) UpsertSecurityPolicy(ctx context.Context, v domain.SecurityPolicy) (domain.SecurityPolicy, error) {
	return readSecurityPolicy(s.pool.QueryRow(ctx, `
 INSERT INTO security_policies (id, repo_id, scan_on_publish, quarantine_enabled, block_severity, block_unscanned, require_signature, scanner_driver)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
 ON CONFLICT (repo_id) DO UPDATE SET scan_on_publish=EXCLUDED.scan_on_publish,
 quarantine_enabled=EXCLUDED.quarantine_enabled, block_severity=EXCLUDED.block_severity,
 block_unscanned=EXCLUDED.block_unscanned, require_signature=EXCLUDED.require_signature,
 scanner_driver=EXCLUDED.scanner_driver, updated_at=NOW() RETURNING `+policyColumns,
		v.ID, v.RepoID, v.ScanOnPublish, v.QuarantineEnabled, v.BlockSeverity, v.BlockUnscanned, v.RequireSignature, v.ScannerDriver))
}

const scanColumns = "id, repo_id, asset_id, asset_path, sha256, scanner, status, critical_count, high_count, medium_count, low_count, unknown_count, findings, error_message, scanned_at, created_at, updated_at"

func readVulnerabilityScan(row pgx.Row) (v domain.VulnerabilityScan, err error) {
	err = row.Scan(&v.ID, &v.RepoID, &v.AssetID, &v.AssetPath, &v.SHA256, &v.Scanner, &v.Status, &v.CriticalCount, &v.HighCount, &v.MediumCount, &v.LowCount, &v.UnknownCount, &v.Findings, &v.ErrorMessage, &v.ScannedAt, &v.CreatedAt, &v.UpdatedAt)
	return v, securityRowError("read vulnerability scan", err)
}

func (s *Store) QueueVulnerabilityScan(ctx context.Context, v domain.VulnerabilityScan, job domain.AsyncJob) (domain.VulnerabilityScan, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return v, domain.Internal("begin scan enqueue", err)
	}
	defer tx.Rollback(ctx)
	out, err := insertVulnerabilityScan(ctx, tx, v)
	if err != nil {
		return out, err
	}
	if _, err := enqueueAsyncJob(ctx, tx, job); err != nil {
		return out, err
	}
	return out, securityRowError("commit scan enqueue", tx.Commit(ctx))
}

func insertVulnerabilityScan(ctx context.Context, db rowQuerier, v domain.VulnerabilityScan) (domain.VulnerabilityScan, error) {
	if v.Findings == nil {
		v.Findings = []domain.VulnerabilityFinding{}
	}
	return readVulnerabilityScan(db.QueryRow(ctx, `
 INSERT INTO vulnerability_scans (id,repo_id,asset_id,asset_path,sha256,scanner,status,critical_count,high_count,medium_count,low_count,unknown_count,findings,error_message,scanned_at)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13::jsonb,$14,$15) RETURNING `+scanColumns,
		v.ID, v.RepoID, v.AssetID, v.AssetPath, v.SHA256, v.Scanner, v.Status, v.CriticalCount, v.HighCount, v.MediumCount, v.LowCount, v.UnknownCount, v.Findings, v.ErrorMessage, v.ScannedAt))
}

func (s *Store) SaveVulnerabilityScan(ctx context.Context, v domain.VulnerabilityScan) (domain.VulnerabilityScan, error) {
	worker, attempt := spi.JobLeaseFromContext(ctx)
	if worker == "" {
		return insertVulnerabilityScan(ctx, s.pool, v)
	}
	if v.Findings == nil {
		v.Findings = []domain.VulnerabilityFinding{}
	}
	return readVulnerabilityScan(s.pool.QueryRow(ctx, `
 WITH lease AS (
   SELECT id FROM async_jobs WHERE id=$1 AND locked_by=$11 AND attempts=$12 AND status='running'
       AND lease_until>NOW() FOR UPDATE
 )
 UPDATE vulnerability_scans SET status=$2, critical_count=$3, high_count=$4, medium_count=$5,
   low_count=$6, unknown_count=$7, findings=$8::jsonb, error_message=$9, scanned_at=$10, updated_at=NOW()
 FROM lease WHERE vulnerability_scans.id=lease.id RETURNING vulnerability_scans.*`,
		v.ID, v.Status, v.CriticalCount, v.HighCount, v.MediumCount, v.LowCount, v.UnknownCount, v.Findings, v.ErrorMessage, v.ScannedAt, worker, attempt))
}

func (s *Store) GetVulnerabilityScan(ctx context.Context, id domain.VulnerabilityScanID) (domain.VulnerabilityScan, error) {
	return readVulnerabilityScan(s.pool.QueryRow(ctx, "SELECT "+scanColumns+" FROM vulnerability_scans WHERE id=$1", id))
}

func (s *Store) GetLatestCompletedScan(ctx context.Context, id domain.RepoID, path, sha string, scanners []string) (domain.VulnerabilityScan, error) {
	return readVulnerabilityScan(s.pool.QueryRow(ctx, `SELECT `+scanColumns+` FROM vulnerability_scans
 WHERE repo_id=$1 AND asset_path=$2 AND sha256=$3 AND status='completed'
   AND (COALESCE(array_length($4::text[], 1), 0) = 0 OR scanner = ANY($4::text[]))
 ORDER BY scanned_at DESC, created_at DESC, id DESC LIMIT 1`, id, path, sha, scanners))
}

func (s *Store) ListVulnerabilityScans(ctx context.Context, id domain.RepoID, path string, limit, offset int) ([]domain.VulnerabilityScan, int64, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	const filter = " FROM vulnerability_scans WHERE repo_id=$1 AND ($2='' OR asset_path=$2)"
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, 0, domain.Internal("begin scan list", err)
	}
	defer tx.Rollback(ctx)
	var total int64
	if err := tx.QueryRow(ctx, "SELECT COUNT(*)"+filter, id, path).Scan(&total); err != nil {
		return nil, 0, domain.Internal("count scans", err)
	}
	rows, err := tx.Query(ctx, "SELECT "+scanColumns+filter+" ORDER BY created_at DESC, id DESC LIMIT $3 OFFSET $4", id, path, limit, max(0, offset))
	items, err := securityRows(rows, err, readVulnerabilityScan)
	if err != nil {
		return nil, 0, err
	}
	return items, total, securityRowError("commit scan list", tx.Commit(ctx))
}

func securityRows[T any](rows pgx.Rows, err error, read func(pgx.Row) (T, error)) ([]T, error) {
	if err != nil {
		return nil, securityRowError("list security records", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (T, error) { return read(row) })
	return items, securityRowError("list security records", err)
}

func securityDelete(tag pgconn.CommandTag, err error) error {
	if err != nil {
		return securityRowError("delete security record", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.NotFound("security record not found")
	}
	return nil
}
