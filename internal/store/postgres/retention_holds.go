package postgres

import (
	"context"
	"errors"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/jackc/pgx/v5"
)

var _ spi.RetentionHoldStore = (*Store)(nil)

// Lock the same repository as publication. A change invalidates outstanding
// plans and cannot interleave with an ongoing cleanup or overwrite.
func (s *Store) ChangeRetentionHolds(ctx context.Context, change domain.RetentionHoldChange) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var revision int64
		err := tx.QueryRow(ctx, `UPDATE repositories SET retention_revision=retention_revision+1
 WHERE id=$1 AND repo_type='hosted' RETURNING retention_revision`, change.RepoID).Scan(&revision)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.Conflict("hosted repository unavailable")
		}
		if err != nil {
			return domain.Internal("lock repository for retention holds", err)
		}
		if change.Duplicates != nil {
			return protectDuplicateSelection(ctx, tx, change)
		}
		for _, target := range change.Targets {
			if err := changeHold(ctx, tx, change, target); err != nil {
				return err
			}
		}
		return nil
	})
}

func changeHold(ctx context.Context, tx pgx.Tx, c domain.RetentionHoldChange, t domain.RetentionHoldTarget) error {
	const expiry = `CASE WHEN $4::int>0 THEN statement_timestamp()+$4::int*interval '24 hours' END`
	query := `DELETE FROM retention_holds WHERE repo_id=$1 AND path=$2 AND sha256=$3 AND revision=$4`
	args := []any{c.RepoID, t.Path, t.SHA256, t.Revision}
	if !c.Release {
		args[3] = c.Days
		if t.Revision == 0 {
			query = `INSERT INTO retention_holds(repo_id,path,sha256,expires_at)
 SELECT repo_id,path,sha256,` + expiry + ` FROM assets WHERE repo_id=$1 AND path=$2 AND sha256=$3
 ON CONFLICT(repo_id,path) DO NOTHING`
		} else {
			args = append(args, t.Revision)
			query = `UPDATE retention_holds SET expires_at=` + expiry + `,revision=nextval('retention_hold_revision'),updated_at=clock_timestamp()
 WHERE repo_id=$1 AND path=$2 AND sha256=$3 AND revision=$5
 AND EXISTS(SELECT 1 FROM assets WHERE repo_id=$1 AND path=$2 AND sha256=$3)`
			if c.ExtendOnly {
				// Compare on the database clock in the same statement as the write.
				query += ` AND expires_at IS NOT NULL AND ($4::int=0 OR expires_at < ` + expiry + `)`
			}
		}
	}
	tag, err := tx.Exec(ctx, query, args...)
	if err != nil {
		return domain.Internal("change retention hold", err)
	}
	if tag.RowsAffected() != 1 {
		return domain.Conflict("file or hold changed; reload before editing")
	}
	return nil
}

func (s *Store) ListRetentionHolds(ctx context.Context, id domain.RepoID, path string, limit, offset int) (domain.RetentionHoldPage, error) {
	var page domain.RetentionHoldPage
	err := s.WithReadSnapshot(ctx, func(ctx context.Context) error {
		db := s.readQueries(ctx)
		const filter = ` FROM retention_holds h WHERE h.repo_id=$1 AND ($2::text='' OR h.path=$2)`
		const soon = `h.expires_at>now() AND h.expires_at<=now()+interval '168 hours'`
		const matches = `EXISTS(SELECT 1 FROM assets a WHERE a.repo_id=h.repo_id AND a.path=h.path AND a.sha256=h.sha256)`
		if err := db.QueryRow(ctx, `SELECT count(*),count(*) FILTER(WHERE `+soon+` AND `+matches+`)`+filter, id, path).Scan(&page.Total, &page.Expiring); err != nil {
			return domain.Internal("count retention holds", err)
		}
		rows, err := db.Query(ctx, `SELECT h.path,h.sha256,h.revision,h.updated_at,h.expires_at,
 CASE WHEN NOT `+matches+` THEN 'unmatched' WHEN h.expires_at<=now() THEN 'expired'
 WHEN `+soon+` THEN 'expiring' ELSE 'active' END`+filter+` ORDER BY (h.expires_at<=now()) IS TRUE,h.expires_at NULLS LAST,h.path LIMIT $3 OFFSET $4`, id, path, limit, offset)
		if err != nil {
			return domain.Internal("list retention holds", err)
		}
		defer rows.Close()
		for rows.Next() {
			var h domain.RetentionHold
			if err := rows.Scan(&h.Path, &h.SHA256, &h.Revision, &h.UpdatedAt, &h.ExpiresAt, &h.State); err != nil {
				return domain.Internal("read retention hold", err)
			}
			page.Items = append(page.Items, h)
		}
		return rows.Err()
	})
	return page, err
}
