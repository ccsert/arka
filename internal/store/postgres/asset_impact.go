package postgres

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

var _ spi.AssetImpactStore = (*Store)(nil)

// Same content at another path is a storage reference, not proof of a
// dependency. Only match recorded build relationships at this exact digest.
func (s *Store) AssetImpact(ctx context.Context, a domain.Asset, namedPrefix string) (domain.AssetImpact, error) {
	var out domain.AssetImpact
	q := s.readQueries(ctx)
	err := q.QueryRow(ctx, `WITH peers AS (
 SELECT path, $5::text<>'' AND starts_with(path,$5) AS named
 FROM assets WHERE repo_id=$1 AND blob_id=$2 AND path<>$3)
 SELECT count(*),count(*) FILTER (WHERE named),
 ARRAY(SELECT path FROM peers ORDER BY named DESC,path LIMIT 10),
 (SELECT count(*) FROM assets WHERE repo_id=$1 AND artifact_id=$4 AND path<>$3),
 EXISTS(SELECT FROM retention_holds WHERE repo_id=$1 AND path=$3 AND sha256=$6 AND (expires_at IS NULL OR expires_at>now()))
 FROM peers`, a.RepoID, a.BlobID, a.Path, a.ArtifactID, namedPrefix, a.SHA256).Scan(&out.OtherPaths, &out.NamedReferences, &out.RelatedPaths, &out.Siblings, &out.Held)
	if err != nil {
		return out, domain.Internal("inspect related paths", err)
	}
	// Count exact storage references, excluding identical digests in other pools.
	err = q.QueryRow(ctx, `WITH shared AS (
 SELECT r.name,count(*) AS paths FROM assets a JOIN repositories r ON a.repo_id=r.id
 WHERE a.blob_id=$1 AND a.repo_id<>$2 GROUP BY r.name)
 SELECT count(*),coalesce(sum(paths),0)::bigint,ARRAY(SELECT name FROM shared ORDER BY name LIMIT 10)
 FROM shared`, a.BlobID, a.RepoID).Scan(&out.SharedRepositories, &out.SharedPaths, &out.SharedRepositoryNames)
	if err != nil {
		return out, domain.Internal("inspect shared storage references", err)
	}
	rows, err := q.Query(ctx, `WITH uses AS (
 SELECT build_id,'output' AS kind FROM build_artifacts WHERE repository_id=$1 AND path=$2 AND sha256=$3
 UNION SELECT build_id,'dependency' FROM build_dependencies WHERE repository_id=$1 AND path=$2 AND sha256=$3
 UNION SELECT p.build_id,'promotion' FROM build_promotions p JOIN build_artifacts a
 ON a.build_id=p.build_id AND a.repository_id=p.source_repository_id
 WHERE p.status='completed' AND (p.target_repository_id=$1 OR p.source_repository_id=$1) AND a.path=$2 AND a.sha256=$3)
 SELECT b.id,b.name,b.number,u.kind,count(*) OVER() FROM uses u JOIN builds b ON b.id=u.build_id
 ORDER BY b.created_at DESC,b.id,u.kind LIMIT 20`, a.RepoID, a.Path, a.SHA256)
	if err != nil {
		return out, domain.Internal("inspect build references", err)
	}
	defer rows.Close()
	for rows.Next() {
		var use domain.AssetBuildUse
		if err := rows.Scan(&use.BuildID, &use.Name, &use.Number, &use.Kind, &out.Total); err != nil {
			return out, domain.Internal("read build reference", err)
		}
		out.Builds = append(out.Builds, use)
	}
	return out, rows.Err()
}

func (s *Store) SharedReferences(ctx context.Context, id domain.RepoID, objects []domain.BlobID) (map[domain.BlobID]int64, int64, error) {
	rows, err := s.readQueries(ctx).Query(ctx, `SELECT blob_id,count(DISTINCT repo_id)
 FROM assets WHERE repo_id<>$1 AND blob_id=ANY($2::uuid[])
 GROUP BY GROUPING SETS ((blob_id),())`, id, objects)
	if err != nil {
		return nil, 0, domain.Internal("count shared dependencies", err)
	}
	defer rows.Close()
	shared := make(map[domain.BlobID]int64)
	var repos int64
	for rows.Next() {
		var blob *domain.BlobID
		var count int64
		if err := rows.Scan(&blob, &count); err != nil {
			return nil, 0, domain.Internal("read shared dependencies", err)
		}
		if blob == nil {
			repos = count
		} else {
			shared[*blob] = count
		}
	}
	return shared, repos, rows.Err()
}

// Keep per-layer lookups off the database round-trip path. Both the
// logical path and the physical pool must belong to this repository.
func (s *Store) ReferenceObjects(ctx context.Context, id domain.RepoID, paths []string) (map[string]domain.Asset, error) {
	result := make(map[string]domain.Asset, len(paths))
	if len(paths) == 0 {
		return result, nil
	}
	rows, err := s.readQueries(ctx).Query(ctx, `SELECT a.path,b.id,b.sha256,b.size_bytes,coalesce(b.storage_key,'')
 FROM assets a JOIN repositories r ON r.id=a.repo_id
 JOIN blobs b ON b.id=a.blob_id AND b.pool_id=r.pool_id AND b.sha256=a.sha256 AND b.size_bytes=a.size_bytes
 WHERE a.repo_id=$1 AND a.path=ANY($2::text[])`, id, paths)
	if err != nil {
		return nil, domain.Internal("read dependency inventory", err)
	}
	defer rows.Close()
	for rows.Next() {
		a := domain.Asset{RepoID: id}
		if err := rows.Scan(&a.Path, &a.BlobID, &a.SHA256, &a.SizeBytes, &a.StorageKey); err != nil {
			return nil, domain.Internal("read dependency object", err)
		}
		result[a.Path] = a
	}
	if err := rows.Err(); err != nil {
		return nil, domain.Internal("scan dependency objects", err)
	}
	return result, nil
}
