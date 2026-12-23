package postgres

import (
	"context"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

var _ spi.RetentionProtectionStore = (*Store)(nil)

func (s *Store) SetRetentionProtection(ctx context.Context, id domain.RepoID, expected time.Time, p domain.RetentionProtection) error {
	tag, err := s.pool.Exec(ctx, `UPDATE retention_policies SET build_protection=$3, protected_prefix=$4,
 updated_at=GREATEST(clock_timestamp(),updated_at+interval '1 microsecond')
 WHERE repo_id=$1 AND updated_at=$2 AND shared_schedule IS NULL AND NOT enabled
 AND NOT COALESCE((combined_rules->>'enabled')::boolean,false)`, id, expected, p.BuildProtection, p.ProtectedPrefix)
	if err != nil {
		return domain.Internal("set retention protection", err)
	}
	if tag.RowsAffected() != 1 {
		return domain.Conflict("reload the policy and pause automation before changing protection")
	}
	return nil
}

const holdReferences = `SELECT path,sha256,'hold'::text AS reason FROM retention_holds
 WHERE repo_id=$1 AND (expires_at IS NULL OR expires_at>now())`

// Each completed promotion covers all recorded outputs from its source,
// including identical files skipped at the destination. A reused path with
// different bytes is a different artifact. Dependencies are not outputs.
const buildReferences = `
 SELECT path,sha256,CASE WHEN bool_or(promoted) THEN 'promoted' ELSE 'build' END AS reason
 FROM (
  SELECT a.path,a.sha256,false AS promoted FROM build_artifacts a
  WHERE a.repository_id=$1 AND $2::text='all'
  UNION ALL
  SELECT a.path,a.sha256,true FROM build_promotions p JOIN build_artifacts a
   ON a.build_id=p.build_id AND a.repository_id=p.source_repository_id
  WHERE p.status='completed' AND (p.source_repository_id=$1 OR p.target_repository_id=$1)
 ) output GROUP BY path,sha256`

// Select at most one veto per path and digest, even if a held file also
// appears in builds. Duplicating a row would consume a keep floor twice.
func retentionReferences(id domain.RepoID, mode string) (string, []any) {
	if mode == "" || mode == "off" {
		return holdReferences, []any{id}
	}
	return `SELECT DISTINCT ON (path,sha256) path,sha256,reason FROM (` + holdReferences + ` UNION ALL ` + buildReferences + `) refs ORDER BY path,sha256,(reason='hold') DESC`, []any{id, mode}
}

func (s *Store) ProtectedRetentionPaths(ctx context.Context, id domain.RepoID, mode string) (map[string]string, error) {
	refs, args := retentionReferences(id, mode)
	rows, err := s.readQueries(ctx).Query(ctx, `WITH refs AS (`+refs+`)
 SELECT a.path,r.reason FROM assets a JOIN refs r ON r.path=a.path AND r.sha256=a.sha256 WHERE a.repo_id=$1`, args...)
	if err != nil {
		return nil, domain.Internal("read protected retention guards", err)
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var path, reason string
		if err := rows.Scan(&path, &reason); err != nil {
			return nil, domain.Internal("decode protected retention guard", err)
		}
		out[path] = reason
	}
	return out, rows.Err()
}
