package postgres

import (
	"context"
	"fmt"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

var _ spi.AssetReviewStore = (*Store)(nil)

const inventoryHolds = ` LEFT JOIN retention_holds h ON h.repo_id=a.repo_id AND h.path=a.path AND h.sha256=a.sha256`
const inventoryFrom = ` FROM assets a JOIN repositories r ON r.id=a.repo_id` + inventoryHolds

// Count each digest across all repositories before applying path and repository
// filters. A single window avoids joining a grouped inventory back to assets
// when nearly all paths have the same digest.
const duplicateFrom = ` FROM (
 SELECT id,xmin,repo_id,path,sha256,blob_id,size_bytes,updated_at,last_downloaded_at,
 count(*) OVER (PARTITION BY sha256) AS copies FROM assets WHERE sha256<>'' AND ($3::text='' OR sha256=$3)
 ) a JOIN repositories r ON r.id=a.repo_id AND a.copies>1` + inventoryHolds

const inventoryWhere = ` WHERE ($1::uuid IS NULL OR a.repo_id=$1)
 AND ($2::text='' OR strpos(lower(a.path),lower($2))>0)
 AND ($3::text='' OR a.sha256=$3)`

func inventoryRevision(copies string) string {
	return `hashtextextended(ROW(a.id,a.xmin,r.name,h.revision,h.expires_at>now(),` + copies + `)::text,0)`
}

// Read inventory only. "Copies" counts paths, not physical blobs or bytes
// recoverable by GC. Apply optional path/repository filters after counting.
func (s *Store) ReviewAssets(ctx context.Context, f domain.AssetReviewFilter) (domain.AssetReviewPage, error) {
	from := inventoryFrom
	copies := "0::bigint"
	predicate := "true"
	order := "a.size_bytes DESC"
	args := []any{f.RepoID, f.Query, f.SHA256, f.MinBytes}
	switch f.View {
	case "large":
	case "idle":
		args = append(args, f.Days)
		predicate = `a.last_downloaded_at IS NOT NULL AND a.last_downloaded_at<now()-$5::int*interval '24 hours'
 AND a.updated_at<now()-$5::int*interval '24 hours'`
		order = "greatest(a.updated_at,a.last_downloaded_at)"
	case "expiring":
		predicate = "h.expires_at>now() AND h.expires_at<=now()+interval '168 hours'"
		order = "h.expires_at"
	case "duplicates":
		from = duplicateFrom
		copies = "a.copies"
		order = "a.copies DESC,a.size_bytes DESC,a.sha256"
	default:
		return domain.AssetReviewPage{}, domain.InvalidInput("unknown inventory view")
	}
	from += inventoryWhere + ` AND a.size_bytes>=$4 AND ` + predicate
	var page domain.AssetReviewPage
	// The optional fingerprint covers the full filtered set before paging.
	// xmin detects in-place updates, while time-based hold state and the
	// catalog-wide copy count can change without touching a selected row.
	revision := "''::text"
	if f.IncludeRevision {
		revision = `bit_xor(` + inventoryRevision(copies) + `) OVER()::text`
	}
	err := s.WithReadSnapshot(ctx, func(ctx context.Context) error {
		db := s.readQueries(ctx)
		// The window count is computed before paging. Only a stale nonzero
		// offset needs a fallback count on the same snapshot.
		sql := `SELECT a.repo_id,r.name,a.path,a.sha256,a.size_bytes,a.updated_at,a.last_downloaded_at,
 h.repo_id IS NOT NULL AND (h.expires_at IS NULL OR h.expires_at>now()),
 CASE WHEN h.expires_at>now() THEN h.expires_at END,COALESCE(h.revision,0),` + copies + `,count(*) OVER(),` + revision + from + " ORDER BY " + order + ",r.name,a.path"
		bounds := fmt.Sprintf(" LIMIT $%d OFFSET $%d", len(args)+1, len(args)+2)
		rows, err := db.Query(ctx, sql+bounds, append(args, f.Limit, f.Offset)...)
		if err != nil {
			return domain.Internal("review repository inventory", err)
		}
		defer rows.Close()
		for rows.Next() {
			var item domain.AssetReview
			if err := rows.Scan(&item.RepoID, &item.RepoName, &item.Path, &item.SHA256, &item.SizeBytes, &item.UpdatedAt, &item.LastDownloadedAt, &item.Held, &item.HeldUntil, &item.HoldRevision, &item.Copies, &page.Total, &page.Revision); err != nil {
				return domain.Internal("read inventory row", err)
			}
			page.Items = append(page.Items, item)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(page.Items) == 0 && f.Offset > 0 {
			return db.QueryRow(ctx, "SELECT count(*)"+from, args...).Scan(&page.Total)
		}
		return nil
	})
	return page, err
}

// ReviewSpace checks the entire selection in one snapshot. Active references
// outside it, file holds and recovery records take precedence over an estimate.
// Legacy addresses may alias storage across pools and require live GC checks.
func (s *Store) ReviewSpace(ctx context.Context, targets []domain.ReviewTarget) ([]domain.ReviewedObject, error) {
	if len(targets) < 1 || len(targets) > 100 {
		return nil, domain.InvalidInput("select between 1 and 100 files")
	}
	ids := make([]domain.RepoID, len(targets))
	paths, digests := make([]string, len(targets)), make([]string, len(targets))
	revisions := make([]int64, len(targets))
	type key struct {
		repo domain.RepoID
		path string
	}
	seen := make(map[key]bool, len(targets))
	for i, t := range targets {
		k := key{t.RepoID, t.Path}
		if seen[k] {
			return nil, domain.InvalidInput("duplicate selected path")
		}
		seen[k] = true
		ids[i], paths[i], digests[i], revisions[i] = t.RepoID, t.Path, t.SHA256, t.HoldRevision
	}
	rows, err := s.readQueries(ctx).Query(ctx, `WITH chosen AS (
 SELECT a.blob_id,count(*) AS selected,sum(a.size_bytes) AS logical,
 bool_or(h.repo_id IS NOT NULL AND (h.expires_at IS NULL OR h.expires_at>now())) AS held,
 bool_or(coalesce(p.recovery_days,0)>0) AS recovery
 FROM unnest($1::uuid[],$2::text[],$3::text[],$4::bigint[]) t(repo_id,path,sha256,revision)
 JOIN assets a ON a.repo_id=t.repo_id AND a.path=t.path AND a.sha256=t.sha256
 LEFT JOIN retention_holds h ON h.repo_id=a.repo_id AND h.path=a.path AND h.sha256=a.sha256
 LEFT JOIN retention_policies p ON p.repo_id=a.repo_id
 WHERE coalesce(h.revision,0)=t.revision
 GROUP BY a.blob_id
)
SELECT b.pool_id,p.name,b.sha256,c.selected,refs.n,b.size_bytes,c.logical,
 `+objectState+`
FROM chosen c `+objectJoins+`
ORDER BY p.name,b.sha256`, ids, paths, digests, revisions)
	if err != nil {
		return nil, domain.Internal("review selected storage", err)
	}
	defer rows.Close()
	var objects []domain.ReviewedObject
	var matched int64
	for rows.Next() {
		var o domain.ReviewedObject
		if err := rows.Scan(&o.PoolID, &o.PoolName, &o.SHA256, &o.Selected, &o.References, &o.Bytes, &o.LogicalBytes, &o.State); err != nil {
			return nil, domain.Internal("read selected storage", err)
		}
		matched += o.Selected
		objects = append(objects, o)
	}
	if err := rows.Err(); err != nil {
		return nil, domain.Internal("read selected storage", err)
	}
	if matched != int64(len(targets)) {
		return nil, domain.Conflict("selected file or hold changed; refresh and select again")
	}
	return objects, nil
}

const objectState = `CASE WHEN refs.n>c.selected THEN 'shared'
 WHEN c.held THEN 'protected'
 WHEN c.recovery OR EXISTS(SELECT FROM retention_recovery_files f WHERE f.blob_id=b.id) THEN 'recovery'
 WHEN b.storage_key IS NULL THEN 'legacy'
 ELSE 'exclusive' END`
const objectJoins = `JOIN blobs b ON b.id=c.blob_id JOIN storage_pools p ON p.id=b.pool_id
CROSS JOIN LATERAL (SELECT count(*) n FROM assets a WHERE a.blob_id=b.id) refs`
