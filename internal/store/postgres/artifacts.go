package postgres

import (
	"context"
	"errors"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/jackc/pgx/v5"
)

func (s *Store) UpsertBlob(ctx context.Context, blob domain.Blob) (domain.Blob, error) {
	if blob.ID.IsZero() {
		blob.ID = domain.NewBlobID()
	}
	var out domain.Blob
	err := s.pool.QueryRow(ctx, `
		INSERT INTO blobs (id, pool_id, sha256, sha1, md5, size_bytes)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (pool_id, sha256) DO UPDATE SET sha256 = EXCLUDED.sha256
		RETURNING id, pool_id, sha256, sha1, md5, size_bytes, created_at
	`, blob.ID, blob.PoolID, blob.SHA256, blob.SHA1, blob.MD5, blob.SizeBytes).Scan(
		&out.ID, &out.PoolID, &out.SHA256, &out.SHA1, &out.MD5, &out.SizeBytes, &out.CreatedAt,
	)
	if err != nil {
		return domain.Blob{}, domain.Internal("upsert blob", err)
	}
	return out, nil
}

func (s *Store) UpsertArtifact(ctx context.Context, art domain.Artifact) (domain.Artifact, error) {
	if art.ID.IsZero() {
		art.ID = domain.NewArtifactID()
	}
	var out domain.Artifact
	err := s.pool.QueryRow(ctx, `
		INSERT INTO artifacts (id, repo_id, namespace, name, version, attributes)
		VALUES ($1, $2, $3, $4, $5, $6::jsonb)
		ON CONFLICT (repo_id, namespace, name, version) DO UPDATE SET
			attributes = EXCLUDED.attributes,
			updated_at = NOW()
		RETURNING id, repo_id, namespace, name, version, attributes, created_at, updated_at
	`, art.ID, art.RepoID, art.Namespace, art.Name, art.Version, ensureJSON(art.Attributes)).Scan(
		&out.ID, &out.RepoID, &out.Namespace, &out.Name, &out.Version, &out.Attributes, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		return domain.Artifact{}, domain.Internal("upsert artifact", err)
	}
	return out, nil
}

func (s *Store) UpsertAsset(ctx context.Context, asset domain.Asset) (domain.Asset, error) {
	return upsertAsset(ctx, s.pool, asset)
}

type rowQuerier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func upsertAsset(ctx context.Context, db rowQuerier, asset domain.Asset) (domain.Asset, error) {
	if asset.ID.IsZero() {
		asset.ID = domain.NewAssetID()
	}
	var out domain.Asset
	err := db.QueryRow(ctx, `
		INSERT INTO assets (id, repo_id, artifact_id, blob_id, path, content_type, size_bytes, sha256, sha1, md5, upstream_etag, cached_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		ON CONFLICT (repo_id, path) DO UPDATE SET
			artifact_id = EXCLUDED.artifact_id,
			blob_id = EXCLUDED.blob_id,
			content_type = EXCLUDED.content_type,
			size_bytes = EXCLUDED.size_bytes,
			sha256 = EXCLUDED.sha256,
			sha1 = EXCLUDED.sha1,
			md5 = EXCLUDED.md5,
			upstream_etag = EXCLUDED.upstream_etag,
			cached_at = EXCLUDED.cached_at,
			updated_at = NOW()
		RETURNING id, repo_id, artifact_id, blob_id, path, content_type, size_bytes, sha256, sha1, md5, upstream_etag, cached_at, created_at, updated_at
	`, asset.ID, asset.RepoID, asset.ArtifactID, asset.BlobID, asset.Path, asset.ContentType,
		asset.SizeBytes, asset.SHA256, asset.SHA1, asset.MD5, asset.UpstreamETag, asset.CachedAt).Scan(
		&out.ID, &out.RepoID, &out.ArtifactID, &out.BlobID, &out.Path, &out.ContentType,
		&out.SizeBytes, &out.SHA256, &out.SHA1, &out.MD5, &out.UpstreamETag, &out.CachedAt,
		&out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		return domain.Asset{}, domain.Internal("upsert asset", err)
	}
	return out, nil
}

var _ spi.QuotaAwareArtifactStore = (*Store)(nil)

func (s *Store) UpsertAssetWithQuota(ctx context.Context, asset domain.Asset, quotaBytes int64) (domain.Asset, int64, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.Asset{}, 0, domain.Internal("begin quota write", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// The locked row is authoritative if quota changed after the caller read the repository.
	var configuredQuota int64
	err = tx.QueryRow(ctx, "SELECT quota_bytes FROM repositories WHERE id = $1 FOR UPDATE", asset.RepoID).Scan(&configuredQuota)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Asset{}, 0, domain.NotFound("repository not found")
	}
	if err != nil {
		return domain.Asset{}, 0, domain.Internal("lock repository quota", err)
	}
	if quotaBytes != configuredQuota {
		quotaBytes = configuredQuota
	}
	var projected int64
	err = tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(size_bytes), 0) + $3::bigint
		FROM assets WHERE repo_id = $1 AND path <> $2
	`, asset.RepoID, asset.Path, asset.SizeBytes).Scan(&projected)
	if err != nil {
		return domain.Asset{}, 0, domain.Internal("calculate repository quota", err)
	}
	if quotaBytes > 0 && projected > quotaBytes {
		return domain.Asset{}, projected, domain.QuotaExceeded("repository storage quota exceeded")
	}
	saved, err := upsertAsset(ctx, tx, asset)
	if err == nil {
		if commitErr := tx.Commit(ctx); commitErr != nil {
			err = domain.Internal("commit asset quota write", commitErr)
		}
	}
	if err != nil {
		return domain.Asset{}, 0, err
	}
	return saved, projected, nil
}

func (s *Store) GetAssetByPath(ctx context.Context, repoID domain.RepoID, path string) (domain.Asset, error) {
	var out domain.Asset
	err := s.pool.QueryRow(ctx, `
		SELECT id, repo_id, artifact_id, blob_id, path, content_type, size_bytes, sha256, sha1, md5, upstream_etag, cached_at, created_at, updated_at
		FROM assets WHERE repo_id = $1 AND path = $2
	`, repoID, path).Scan(
		&out.ID, &out.RepoID, &out.ArtifactID, &out.BlobID, &out.Path, &out.ContentType,
		&out.SizeBytes, &out.SHA256, &out.SHA1, &out.MD5, &out.UpstreamETag, &out.CachedAt,
		&out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Asset{}, domain.NotFound("asset not found")
	}
	if err != nil {
		return domain.Asset{}, domain.Internal("get asset", err)
	}
	return out, nil
}

func (s *Store) DeleteAssetByPath(ctx context.Context, repoID domain.RepoID, path string) error {
	tag, err := s.pool.Exec(ctx, "DELETE FROM assets WHERE repo_id = $1 AND path = $2", repoID, path)
	if err != nil {
		return domain.Internal("delete asset", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.NotFound("asset not found")
	}
	return nil
}

func (s *Store) ListAssets(ctx context.Context, repoID domain.RepoID, prefix string, limit int, offset int) ([]domain.Asset, int64, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	likePrefix := prefix + "%"

	var total int64
	if err := s.pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM assets WHERE repo_id = $1 AND ($2 = '' OR path LIKE $3)
	`, repoID, prefix, likePrefix).Scan(&total); err != nil {
		return nil, 0, domain.Internal("count assets", err)
	}

	rows, err := s.pool.Query(ctx, `
		SELECT id, repo_id, artifact_id, blob_id, path, content_type, size_bytes, sha256, sha1, md5, upstream_etag, cached_at, created_at, updated_at
		FROM assets
		WHERE repo_id = $1 AND ($2 = '' OR path LIKE $3)
		ORDER BY path ASC
		LIMIT $4 OFFSET $5
	`, repoID, prefix, likePrefix, limit, offset)
	if err != nil {
		return nil, 0, domain.Internal("list assets", err)
	}
	defer rows.Close()

	var items []domain.Asset
	for rows.Next() {
		var a domain.Asset
		if err := rows.Scan(
			&a.ID, &a.RepoID, &a.ArtifactID, &a.BlobID, &a.Path, &a.ContentType,
			&a.SizeBytes, &a.SHA256, &a.SHA1, &a.MD5, &a.UpstreamETag, &a.CachedAt,
			&a.CreatedAt, &a.UpdatedAt,
		); err != nil {
			return nil, 0, domain.Internal("scan asset", err)
		}
		items = append(items, a)
	}
	return items, total, rows.Err()
}

func (s *Store) ListArtifacts(ctx context.Context, repoID domain.RepoID, query string, limit int, offset int) ([]domain.Artifact, int64, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	pattern := "%" + query + "%"

	var total int64
	if err := s.pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM artifacts
		WHERE repo_id = $1 AND ($2 = '' OR name ILIKE $3 OR namespace ILIKE $3 OR version ILIKE $3)
	`, repoID, query, pattern).Scan(&total); err != nil {
		return nil, 0, domain.Internal("count artifacts", err)
	}

	rows, err := s.pool.Query(ctx, `
		SELECT id, repo_id, namespace, name, version, attributes, created_at, updated_at
		FROM artifacts
		WHERE repo_id = $1 AND ($2 = '' OR name ILIKE $3 OR namespace ILIKE $3 OR version ILIKE $3)
		ORDER BY updated_at DESC, name ASC
		LIMIT $4 OFFSET $5
	`, repoID, query, pattern, limit, offset)
	if err != nil {
		return nil, 0, domain.Internal("list artifacts", err)
	}
	defer rows.Close()

	var items []domain.Artifact
	for rows.Next() {
		var a domain.Artifact
		if err := rows.Scan(&a.ID, &a.RepoID, &a.Namespace, &a.Name, &a.Version, &a.Attributes, &a.CreatedAt, &a.UpdatedAt); err != nil {
			return nil, 0, domain.Internal("scan artifact", err)
		}
		items = append(items, a)
	}
	return items, total, rows.Err()
}

func (s *Store) RepositoryStats(ctx context.Context, repoID domain.RepoID) (int64, int64, error) {
	var count, bytes int64
	err := s.pool.QueryRow(ctx, `
		SELECT COUNT(*), COALESCE(SUM(size_bytes), 0) FROM assets WHERE repo_id = $1
	`, repoID).Scan(&count, &bytes)
	if err != nil {
		return 0, 0, domain.Internal("repository stats", err)
	}
	return count, bytes, nil
}

func (s *Store) OverviewStats(ctx context.Context) (spi.OverviewStats, error) {
	var st spi.OverviewStats
	err := s.pool.QueryRow(ctx, `
		SELECT
			(SELECT COUNT(*) FROM repositories),
			(SELECT COUNT(*) FROM artifacts),
			(SELECT COUNT(*) FROM assets),
			(SELECT COUNT(*) FROM blobs),
			(SELECT COALESCE(SUM(size_bytes), 0) FROM blobs)
	`).Scan(&st.Repositories, &st.Artifacts, &st.Assets, &st.UniqueBlobs, &st.TotalBytes)
	if err != nil {
		return spi.OverviewStats{}, domain.Internal("overview stats", err)
	}
	return st, nil
}
