package postgres

import (
	"context"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/jackc/pgx/v5"
)

func (s *Store) DeleteAssetsIfUnchanged(ctx context.Context, repo domain.RepoID, assets []domain.Asset) ([]domain.AssetID, error) {
	ids := make([]domain.AssetID, len(assets))
	dates := make([]time.Time, len(assets))
	blobs := make([]domain.BlobID, len(assets))
	sizes := make([]int64, len(assets))
	downloads := make([]*time.Time, len(assets))
	for i, a := range assets {
		if a.RepoID != repo {
			return nil, domain.InvalidInput("mixed repositories in retention batch")
		}
		ids[i], dates[i], blobs[i], sizes[i] = a.ID, a.UpdatedAt, a.BlobID, a.SizeBytes
		downloads[i] = a.LastDownloadedAt
	}
	var deleted []domain.AssetID
	err := s.withRepositoryWrite(ctx, repo, func(tx pgx.Tx, _ lockedRepositoryUsage) error {
		rows, err := tx.Query(ctx, `DELETE FROM assets a USING unnest($2::uuid[], $3::timestamptz[], $4::uuid[], $5::bigint[], $6::timestamptz[]) old(id,updated,blob,size,downloaded)
			WHERE a.repo_id=$1 AND a.id=old.id AND a.updated_at=old.updated AND a.blob_id=old.blob AND a.size_bytes=old.size
 AND a.last_downloaded_at IS NOT DISTINCT FROM old.downloaded
			RETURNING a.id`, repo, ids, dates, blobs, sizes, downloads)
		if err != nil {
			return err
		}
		deleted, err = pgx.CollectRows(rows, pgx.RowTo[domain.AssetID])
		return err
	})
	return deleted, err
}
