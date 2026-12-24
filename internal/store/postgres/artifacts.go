package postgres

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func (s *Store) UpsertArtifact(ctx context.Context, art domain.Artifact) (domain.Artifact, error) {
	if art.ID.IsZero() {
		art.ID = domain.NewArtifactID()
	}
	var out domain.Artifact
	err := s.readQueries(ctx).QueryRow(ctx, `
		INSERT INTO artifacts (id, repo_id, namespace, name, version, attributes)
		VALUES ($1, $2, $3, $4, $5, $6::jsonb)
		ON CONFLICT (repo_id, namespace, name, version) DO UPDATE SET
			attributes = artifacts.attributes || EXCLUDED.attributes,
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
	saved, _, err := s.UpsertAssetWithQuota(ctx, asset, 0)
	return saved, err
}

func (s *Store) TouchProxyAssetCache(ctx context.Context, observed domain.Asset, cachedAt time.Time, etag string) (domain.Asset, bool, error) {
	asset, err := scanAsset(s.pool.QueryRow(ctx, `
		UPDATE assets
		SET cached_at = GREATEST(cached_at, $5), upstream_etag = COALESCE(NULLIF($6, ''), upstream_etag)
		WHERE id = $1 AND blob_id = $2 AND upstream_etag = $3 AND cached_at = $4
		  AND upstream_source_url_hash = $7
		RETURNING `+assetColumns, observed.ID, observed.BlobID, observed.UpstreamETag, observed.CachedAt, cachedAt, etag, observed.UpstreamSourceURLHash))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Asset{}, false, nil
	}
	if err != nil {
		return domain.Asset{}, false, domain.Internal("touch proxy asset cache", err)
	}
	return asset, true, nil
}

type rowQuerier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func upsertAsset(ctx context.Context, db rowQuerier, asset domain.Asset) (domain.Asset, error) {
	if asset.ID.IsZero() {
		asset.ID = domain.NewAssetID()
	}
	out, err := scanAsset(db.QueryRow(ctx, `
		INSERT INTO assets (id, repo_id, artifact_id, blob_id, path, content_type, size_bytes, sha256, sha1, md5, upstream_etag, cached_at, sha512, uploader, uploader_ip, origin, upstream_source_url_hash,role_override,variant_attributes)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, COALESCE(NULLIF($16, ''), 'upload'), $17,$18,NULLIF($19::text,'')::jsonb)`+assetConflictReturning, asset.ID, asset.RepoID, asset.ArtifactID, asset.BlobID, asset.Path, asset.ContentType,
		asset.SizeBytes, asset.SHA256, asset.SHA1, asset.MD5, asset.UpstreamETag, asset.CachedAt,
		asset.SHA512, asset.Uploader, asset.UploaderIP, asset.Origin, asset.UpstreamSourceURLHash, asset.RoleOverride, asset.VariantAttributes))
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23503" && pgErr.ConstraintName == "assets_blob_id_fkey" {
			return domain.Asset{}, domain.Conflict("blob changed during publication, retry the upload")
		}
		return domain.Asset{}, domain.Internal("upsert asset", err)
	}
	return out, nil
}

const assetConflictReturning = `
		ON CONFLICT (repo_id, path) DO UPDATE SET
			artifact_id = EXCLUDED.artifact_id,
 role_override=EXCLUDED.role_override, variant_attributes=EXCLUDED.variant_attributes,
			blob_id = EXCLUDED.blob_id,
			content_type = EXCLUDED.content_type,
			size_bytes = EXCLUDED.size_bytes,
			sha256 = EXCLUDED.sha256,
			sha1 = EXCLUDED.sha1,
			md5 = EXCLUDED.md5,
			upstream_etag = EXCLUDED.upstream_etag,
			upstream_source_url_hash = EXCLUDED.upstream_source_url_hash,
			cached_at = EXCLUDED.cached_at,
			sha512 = EXCLUDED.sha512,
			uploader = EXCLUDED.uploader,
			uploader_ip = EXCLUDED.uploader_ip,
			origin = EXCLUDED.origin,
			updated_at = NOW()
		RETURNING ` + assetColumns

const assetColumns = "id, repo_id, artifact_id, blob_id, path, content_type, size_bytes, sha256, sha1, md5, upstream_etag, cached_at, created_at, updated_at" +
	", sha512, uploader, uploader_ip, origin, download_count, last_downloaded_at, upstream_source_url_hash, role_override, COALESCE(variant_attributes::text,'')" +
	", COALESCE((SELECT storage_key FROM blobs WHERE blobs.id = assets.blob_id), '')"

func scanAsset(row pgx.Row) (a domain.Asset, err error) {
	err = row.Scan(&a.ID, &a.RepoID, &a.ArtifactID, &a.BlobID, &a.Path, &a.ContentType,
		&a.SizeBytes, &a.SHA256, &a.SHA1, &a.MD5, &a.UpstreamETag, &a.CachedAt, &a.CreatedAt, &a.UpdatedAt,
		&a.SHA512, &a.Uploader, &a.UploaderIP, &a.Origin, &a.DownloadCount, &a.LastDownloadedAt, &a.UpstreamSourceURLHash, &a.RoleOverride, &a.VariantAttributes, &a.StorageKey)
	return a, err
}

var _ spi.QuotaAwareArtifactStore = (*Store)(nil)

func (s *Store) UpsertAssetWithQuota(ctx context.Context, asset domain.Asset, _ int64) (domain.Asset, int64, error) {
	return s.WriteAsset(ctx, asset, false)
}

func (s *Store) WriteAsset(ctx context.Context, asset domain.Asset, mutable bool) (domain.Asset, int64, error) {
	if asset.Origin == "migration" {
		write := &migrationWrite{ctx: ctx, asset: asset, mutable: mutable}
		s.migrationWrites.run(asset.RepoID, write, s.flushMigrationWrites)
		return write.saved, write.bytes, write.err
	}
	return s.upsertAccountedAsset(ctx, asset, mutable, false)
}

func (s *Store) WriteReindexMetadata(ctx context.Context, asset domain.Asset) (domain.Asset, int64, error) {
	if asset.ArtifactID != nil {
		return domain.Asset{}, 0, domain.InvalidInput("generated metadata cannot be a component asset")
	}
	return s.upsertAccountedAsset(ctx, asset, true, true)
}

func (s *Store) upsertAccountedAsset(ctx context.Context, asset domain.Asset, mutable, reindexMetadata bool) (saved domain.Asset, projected int64, err error) {
	err = s.withRepositoryWrite(ctx, asset.RepoID, func(tx pgx.Tx, usage lockedRepositoryUsage) error {
		if reindexMetadata && usage.repoType != domain.RepoTypeHosted {
			return domain.InvalidState("generated metadata requires a hosted repository")
		}
		if usage.repoType == domain.RepoTypeHosted {
			switch usage.policy {
			case domain.WriteDeny:
				return domain.WritesDenied()
			case domain.WriteOnce:
				if !mutable {
					old, lookupErr := scanAsset(tx.QueryRow(ctx, "SELECT "+assetColumns+" FROM assets WHERE repo_id=$1 AND path=$2", asset.RepoID, asset.Path))
					switch {
					case lookupErr == nil:
						if old.SHA256 != asset.SHA256 {
							err := domain.Conflict("repository write policy protects this published path")
							err.Cause = domain.ErrWritePolicy
							return err
						}
						saved, projected = old, usage.bytes
						return nil
					case !errors.Is(lookupErr, pgx.ErrNoRows):
						return lookupErr
					}
				}
			}
		}
		// Reject doomed writes before inserting index entries or checking blob FKs.
		// An overwrite can release space, so consult its old size under the repository lock.
		if !reindexMetadata && usage.quota > 0 && asset.SizeBytes > usage.quota-usage.bytes {
			var previous int64
			if err := tx.QueryRow(ctx, `SELECT coalesce((SELECT size_bytes FROM assets
				WHERE repo_id=$1 AND path=$2),0)`, asset.RepoID, asset.Path).Scan(&previous); err != nil {
				return domain.Internal("read replaced asset size", err)
			}
			base := usage.bytes - previous
			if asset.SizeBytes > usage.quota-base {
				projected = math.MaxInt64
				if asset.SizeBytes <= math.MaxInt64-base {
					projected = base + asset.SizeBytes
				}
				return domain.QuotaExceeded("repository storage quota exceeded")
			}
		}
		exempt := reindexMetadata && usage.quota > 0
		if exempt {
			if _, err := tx.Exec(ctx, "SELECT set_config('arka.reindex_metadata_repository',$1,true)", asset.RepoID.String()); err != nil {
				return domain.Internal("authorize generated metadata accounting", err)
			}
		}
		// ON CONFLICT locks the old asset before the accounting trigger applies its delta.
		var err error
		saved, err = upsertAsset(ctx, tx, asset)
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "AK001" {
				projected, _ = strconv.ParseInt(pgErr.Detail, 10, 64)
				return domain.QuotaExceeded("repository storage quota exceeded")
			}
			return err
		}
		if exempt {
			// The publication may continue with ordinary assets in this transaction.
			if _, err := tx.Exec(ctx, "SELECT set_config('arka.reindex_metadata_repository','',true)"); err != nil {
				return domain.Internal("clear generated metadata accounting authorization", err)
			}
		}
		return tx.QueryRow(ctx, "SELECT used_bytes FROM repositories WHERE id=$1", asset.RepoID).Scan(&projected)
	})
	if err != nil {
		return domain.Asset{}, projected, err
	}
	return saved, projected, nil
}

type lockedRepositoryUsage struct {
	quota, bytes int64
	repoType     domain.RepoType
	policy       domain.WritePolicy
}

// All managed asset mutations take the repository lock before touching asset rows.
// The database triggers account for actual changes, including bulk or older writers.
func (s *Store) withRepositoryWrite(ctx context.Context, id domain.RepoID, write func(pgx.Tx, lockedRepositoryUsage) error) error {
	lockedWrite := func(tx pgx.Tx) error {
		var usage lockedRepositoryUsage
		err := tx.QueryRow(ctx, "SELECT quota_bytes,used_bytes,repo_type,write_policy FROM repositories WHERE id=$1 FOR NO KEY UPDATE", id).Scan(&usage.quota, &usage.bytes, &usage.repoType, &usage.policy)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.NotFound("repository not found")
		}
		if err != nil {
			return domain.Internal("lock repository", err)
		}
		return write(tx, usage)
	}
	if p, ok := ctx.Value(publicationKey{}).(publication); ok && p.store == s && p.repo == id {
		return lockedWrite(p.tx)
	}
	return pgx.BeginFunc(ctx, s.pool, lockedWrite)
}

func (s *Store) GetAssetByPath(ctx context.Context, repoID domain.RepoID, path string) (domain.Asset, error) {
	out, err := scanAsset(s.readQueries(ctx).QueryRow(ctx, `SELECT `+assetColumns+`
  FROM assets WHERE repo_id = $1 AND path = $2
 `, repoID, path))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Asset{}, domain.NotFound("asset not found")
	}
	if err != nil {
		return domain.Asset{}, domain.Internal("get asset", err)
	}
	return out, nil
}

func (s *Store) DeleteAssetByPath(ctx context.Context, repoID domain.RepoID, path string) error {
	return s.withRepositoryWrite(ctx, repoID, func(tx pgx.Tx, usage lockedRepositoryUsage) error {
		if usage.repoType == domain.RepoTypeHosted && usage.policy == domain.WriteDeny {
			return domain.WritesDenied()
		}
		tag, err := tx.Exec(ctx, "DELETE FROM assets WHERE repo_id = $1 AND path = $2", repoID, path)
		if err != nil {
			return domain.Internal("delete asset", err)
		}
		if tag.RowsAffected() == 0 {
			return domain.NotFound("asset not found")
		}
		return nil
	})
}

// DeleteAssetIfUnchanged skips assets replaced after the retention scan.
func (s *Store) DeleteAssetIfUnchanged(ctx context.Context, a domain.Asset) (bool, error) {
	ids, err := s.DeleteAssetsIfUnchanged(ctx, a.RepoID, []domain.Asset{a})
	return len(ids) > 0, err
}

func (s *Store) ListAssets(ctx context.Context, repoID domain.RepoID, prefix string, limit int, offset int) ([]domain.Asset, int64, error) {
	if limit <= 0 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	likePrefix := treeLikeEscape.Replace(prefix) + "%"

	var total int64
	if err := s.pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM assets WHERE repo_id = $1 AND ($2 = '' OR path LIKE $3)
	`, repoID, prefix, likePrefix).Scan(&total); err != nil {
		return nil, 0, domain.Internal("count assets", err)
	}

	rows, err := s.pool.Query(ctx, `
		SELECT `+assetColumns+`
		FROM assets
		WHERE repo_id = $1 AND ($2 = '' OR path LIKE $3)
		ORDER BY path ASC
		LIMIT $4 OFFSET $5
	`, repoID, prefix, likePrefix, limit, offset)
	if err != nil {
		return nil, 0, domain.Internal("list assets", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Asset, error) { return scanAsset(row) })
	if err != nil {
		return nil, 0, domain.Internal("scan assets", err)
	}
	return items, total, nil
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
		ORDER BY updated_at DESC, name ASC, id ASC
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
	err := s.readQueries(ctx).QueryRow(ctx, `
		SELECT coalesce(max(asset_count),0),coalesce(max(used_bytes),0) FROM repositories WHERE id=$1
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
			r.n, (SELECT COUNT(*) FROM artifacts), r.assets, b.n, b.bytes
		FROM (SELECT count(*) n,coalesce(sum(asset_count),0) assets FROM repositories) r
		CROSS JOIN (SELECT count(*) n,coalesce(sum(size_bytes),0) bytes FROM blobs) b
	`).Scan(&st.Repositories, &st.Artifacts, &st.Assets, &st.UniqueBlobs, &st.TotalBytes)
	if err != nil {
		return spi.OverviewStats{}, domain.Internal("overview stats", err)
	}
	return st, nil
}

func (s *Store) GetArtifactByID(ctx context.Context, repoID domain.RepoID, id domain.ArtifactID) (domain.Artifact, error) {
	var a domain.Artifact
	err := s.readQueries(ctx).QueryRow(ctx, `
  SELECT id, repo_id, namespace, name, version, attributes, created_at, updated_at
  FROM artifacts WHERE repo_id = $1 AND id = $2
 `, repoID, id).Scan(&a.ID, &a.RepoID, &a.Namespace, &a.Name, &a.Version, &a.Attributes, &a.CreatedAt, &a.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Artifact{}, domain.NotFound("artifact not found")
	}
	if err != nil {
		return domain.Artifact{}, domain.Internal("get artifact", err)
	}
	return a, nil
}

func (s *Store) ListAssetsByArtifact(ctx context.Context, repoID domain.RepoID, id domain.ArtifactID) ([]domain.Asset, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+assetColumns+`
  FROM assets WHERE repo_id = $1 AND artifact_id = $2 ORDER BY path
 `, repoID, id)
	if err != nil {
		return nil, domain.Internal("list artifact assets", err)
	}
	assets, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Asset, error) { return scanAsset(row) })
	if err != nil {
		return nil, domain.Internal("scan artifact assets", err)
	}
	return assets, nil
}

func (s *Store) ListAssetsByArtifactPage(ctx context.Context, repoID domain.RepoID, artifactID domain.ArtifactID, prefix string, limit int, offset int) ([]domain.Asset, int64, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	likePrefix := treeLikeEscape.Replace(prefix) + "%"

	var total int64
	if err := s.pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM assets WHERE repo_id = $1 AND artifact_id = $2 AND ($3 = '' OR path LIKE $4)
	`, repoID, artifactID, prefix, likePrefix).Scan(&total); err != nil {
		return nil, 0, domain.Internal("count artifact assets", err)
	}

	rows, err := s.pool.Query(ctx, `
		SELECT `+assetColumns+`
		FROM assets
		WHERE repo_id = $1 AND artifact_id = $2 AND ($3 = '' OR path LIKE $4)
		ORDER BY path ASC
		LIMIT $5 OFFSET $6
	`, repoID, artifactID, prefix, likePrefix, limit, offset)
	if err != nil {
		return nil, 0, domain.Internal("list artifact assets page", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Asset, error) { return scanAsset(row) })
	if err != nil {
		return nil, 0, domain.Internal("scan artifact assets page", err)
	}
	return items, total, nil
}

func (s *Store) RepositoryStatsBatch(ctx context.Context, ids []domain.RepoID) (map[domain.RepoID]spi.OverviewStats, error) {
	rows, err := s.readQueries(ctx).Query(ctx, `SELECT id,asset_count,used_bytes FROM repositories WHERE id=ANY($1::uuid[])`, ids)
	if err != nil {
		return nil, domain.Internal("list repository usage", err)
	}
	defer rows.Close()
	result := make(map[domain.RepoID]spi.OverviewStats, len(ids))
	for rows.Next() {
		var id domain.RepoID
		var st spi.OverviewStats
		if err := rows.Scan(&id, &st.Assets, &st.TotalBytes); err != nil {
			return nil, err
		}
		result[id] = st
	}
	return result, rows.Err()
}

// ScanAssetsAfter reads an ordered internal page without counting or skipping earlier rows.
func (s *Store) ScanAssetsAfter(ctx context.Context, id domain.RepoID, prefix, afterPath string, limit int) ([]domain.Asset, error) {
	if limit <= 0 {
		return nil, domain.InvalidInput("positive scan limit required")
	}
	query := "SELECT " + assetColumns + " FROM assets WHERE repo_id=$1"
	args := []any{id, limit}
	if prefix != "" {
		query += " AND path LIKE $3"
		args = append(args, treeLikeEscape.Replace(prefix)+"%")
	}
	if afterPath != "" {
		query += fmt.Sprintf(" AND path > $%d", len(args)+1)
		args = append(args, afterPath)
	}
	rows, err := s.readQueries(ctx).Query(ctx, query+" ORDER BY path LIMIT $2", args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Asset, error) { return scanAsset(row) })
}

func (s *Store) GetAssetByID(ctx context.Context, id domain.AssetID) (domain.Asset, error) {
	asset, err := scanAsset(s.readQueries(ctx).QueryRow(ctx, "SELECT "+assetColumns+" FROM assets WHERE id=$1", id))
	return asset, securityRowError("read asset by ID", err)
}
