package postgres

import (
	"context"
	"strconv"

	"github.com/ccsert/arka/internal/domain"
	"github.com/jackc/pgx/v5"
)

const duplicateRows = duplicateFrom + inventoryWhere

// Each group has its own revision so confirming a hold in one repository
// does not invalidate an unrelated repository in the same review.
func (s *Store) ReviewDuplicateSpace(ctx context.Context, d domain.DuplicateSelection, offset int) (domain.DuplicateSpace, error) {
	var out domain.DuplicateSpace
	if offset < 0 || d.Total < 1 || d.Revision == "" {
		return out, domain.InvalidInput("provide a reviewed duplicate selection")
	}
	err := s.WithReadSnapshot(ctx, func(ctx context.Context) error {
		db := s.readQueries(ctx)
		rows, err := db.Query(ctx, `SELECT a.repo_id,r.name,count(*),
    count(*) FILTER(WHERE h.repo_id IS NOT NULL AND h.expires_at IS NULL),
    max(h.expires_at) FILTER(WHERE h.expires_at>now()),bit_xor(`+inventoryRevision("a.copies")+`)
    `+duplicateRows+` GROUP BY a.repo_id,r.name ORDER BY r.name`, d.RepoID, d.Query, d.SHA256)
		if err != nil {
			return domain.Internal("group duplicate selection", err)
		}
		defer rows.Close()
		var count, revision int64
		for rows.Next() {
			var g domain.ReviewedRepository
			var rev int64
			if err := rows.Scan(&g.RepoID, &g.Name, &g.Paths, &g.Permanent, &g.LatestExpiry, &rev); err != nil {
				return domain.Internal("read duplicate group", err)
			}
			count += g.Paths
			revision ^= rev
			g.Revision = strconv.FormatInt(rev, 10)
			out.Groups = append(out.Groups, g)
		}
		if err := rows.Err(); err != nil {
			return domain.Internal("read duplicate groups", err)
		}
		if count != d.Total || strconv.FormatInt(revision, 10) != d.Revision {
			return domain.Conflict("duplicate selection changed; select again")
		}
		// Compute totals on the full result before paging by physical object.
		objects, err := db.Query(ctx, `WITH chosen AS (
    SELECT a.blob_id,count(*) AS selected,sum(a.size_bytes) AS logical,
    bool_or(h.repo_id IS NOT NULL AND (h.expires_at IS NULL OR h.expires_at>now())) AS held,
    bool_or(coalesce(p.recovery_days,0)>0) AS recovery `+duplicateFrom+
			` LEFT JOIN retention_policies p ON p.repo_id=a.repo_id `+inventoryWhere+` GROUP BY a.blob_id
   ), classified AS MATERIALIZED (
    SELECT b.pool_id,p.name,b.sha256,c.selected,refs.n,b.size_bytes,c.logical,`+objectState+` AS state
    FROM chosen c `+objectJoins+`
   )
   SELECT *,count(*) OVER(),sum(logical) OVER(),sum(size_bytes) OVER(),
    coalesce(sum(size_bytes) FILTER(WHERE state='exclusive') OVER(),0)
   FROM classified ORDER BY name,pool_id,sha256 LIMIT 100 OFFSET $4`, d.RepoID, d.Query, d.SHA256, offset)
		if err != nil {
			return domain.Internal("review duplicate storage", err)
		}
		defer objects.Close()
		for objects.Next() {
			var o domain.ReviewedObject
			if err := objects.Scan(&o.PoolID, &o.PoolName, &o.SHA256, &o.Selected, &o.References, &o.Bytes, &o.LogicalBytes, &o.State, &out.Total, &out.LogicalBytes, &out.RegisteredBytes, &out.ExclusiveBytes); err != nil {
				return domain.Internal("read duplicate storage", err)
			}
			out.Objects = append(out.Objects, o)
		}
		if err := objects.Err(); err != nil {
			return domain.Internal("read duplicate objects", err)
		}
		if len(out.Objects) == 0 {
			return domain.InvalidInput("invalid duplicate object offset")
		}
		return nil
	})
	return out, err
}

// The caller holds the repository publication lock. Recheck membership in
// the write statement. Any skipped update rolls back the whole repository.
func protectDuplicateSelection(ctx context.Context, tx pgx.Tx, c domain.RetentionHoldChange) error {
	d := c.Duplicates
	if !c.ExtendOnly || c.Release || len(c.Targets) != 0 || d.RepoID == nil || *d.RepoID != c.RepoID || d.Total < 1 || d.Revision == "" || c.Days < 0 || c.Days > 3650 {
		return domain.InvalidInput("invalid duplicate protection scope")
	}
	var matched, changed int64
	err := tx.QueryRow(ctx, `WITH picked AS MATERIALIZED (
    SELECT a.repo_id,a.path,a.sha256,h.repo_id IS NOT NULL AND h.expires_at IS NULL AS permanent,
    `+inventoryRevision("a.copies")+` AS fingerprint `+duplicateRows+`
   ), confirmed AS (
    SELECT count(*) FILTER(WHERE NOT permanent) AS eligible FROM picked
    HAVING count(*)=$4 AND bit_xor(fingerprint)::text=$5
   ), written AS (
    INSERT INTO retention_holds AS h(repo_id,path,sha256,expires_at)
    SELECT repo_id,path,sha256,CASE WHEN $6::int>0 THEN statement_timestamp()+$6::int*interval '24 hours' END
    FROM picked CROSS JOIN confirmed WHERE NOT permanent
    ON CONFLICT(repo_id,path) DO UPDATE SET expires_at=excluded.expires_at,
      revision=nextval('retention_hold_revision'),updated_at=clock_timestamp()
    WHERE h.sha256=excluded.sha256 AND h.expires_at IS NOT NULL
      AND (excluded.expires_at IS NULL OR excluded.expires_at>h.expires_at)
    RETURNING 1
   )
   SELECT coalesce((SELECT eligible FROM confirmed),0),(SELECT count(*) FROM written)`,
		c.RepoID, d.Query, d.SHA256, d.Total, d.Revision, c.Days).Scan(&matched, &changed)
	if err != nil {
		return domain.Internal("extend duplicate file holds", err)
	}
	if matched == 0 || changed != matched {
		return domain.Conflict("duplicate selection or protection changed; review again")
	}
	return nil
}
