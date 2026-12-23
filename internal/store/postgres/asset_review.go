package postgres

import (
	"context"
	"fmt"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

var _ spi.AssetReviewStore = (*Store)(nil)

// Read inventory only. "Copies" counts paths, not physical blobs or bytes
// recoverable by GC. Apply optional path/repository filters after counting.
func (s *Store) ReviewAssets(ctx context.Context, f domain.AssetReviewFilter) ([]domain.AssetReview, int64, error) {
	from := ` FROM assets a JOIN repositories r ON r.id=a.repo_id
 LEFT JOIN retention_holds h ON h.repo_id=a.repo_id AND h.path=a.path AND h.sha256=a.sha256`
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
		from += ` JOIN (SELECT sha256,count(*) n FROM assets WHERE sha256<>'' AND ($3::text='' OR sha256=$3)
 GROUP BY sha256 HAVING count(*)>1) d ON d.sha256=a.sha256`
		copies = "d.n"
		order = "d.n DESC,a.size_bytes DESC,a.sha256"
	default:
		return nil, 0, domain.InvalidInput("unknown inventory view")
	}
	from += ` WHERE ($1::uuid IS NULL OR a.repo_id=$1)
 AND ($2::text='' OR strpos(lower(a.path),lower($2))>0)
 AND ($3::text='' OR a.sha256=$3) AND a.size_bytes>=$4 AND ` + predicate
	var total int64
	items := []domain.AssetReview{}
	err := s.WithReadSnapshot(ctx, func(ctx context.Context) error {
		db := s.readQueries(ctx)
		// The window count is computed before paging. Only a stale nonzero
		// offset needs a fallback count on the same snapshot.
		sql := `SELECT a.repo_id,r.name,a.path,a.sha256,a.size_bytes,a.updated_at,a.last_downloaded_at,
 h.repo_id IS NOT NULL AND (h.expires_at IS NULL OR h.expires_at>now()),
 CASE WHEN h.expires_at>now() THEN h.expires_at END,COALESCE(h.revision,0),` + copies + `,count(*) OVER()` + from + " ORDER BY " + order + ",r.name,a.path"
		bounds := fmt.Sprintf(" LIMIT $%d OFFSET $%d", len(args)+1, len(args)+2)
		rows, err := db.Query(ctx, sql+bounds, append(args, f.Limit, f.Offset)...)
		if err != nil {
			return domain.Internal("review repository inventory", err)
		}
		defer rows.Close()
		for rows.Next() {
			var item domain.AssetReview
			if err := rows.Scan(&item.RepoID, &item.RepoName, &item.Path, &item.SHA256, &item.SizeBytes, &item.UpdatedAt, &item.LastDownloadedAt, &item.Held, &item.HeldUntil, &item.HoldRevision, &item.Copies, &total); err != nil {
				return domain.Internal("read inventory row", err)
			}
			items = append(items, item)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(items) == 0 && f.Offset > 0 {
			return db.QueryRow(ctx, "SELECT count(*)"+from, args...).Scan(&total)
		}
		return nil
	})
	return items, total, err
}
