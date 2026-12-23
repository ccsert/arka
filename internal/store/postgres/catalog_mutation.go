package postgres

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/jackc/pgx/v5"
)

var _ spi.AssetMutationStore = (*Store)(nil)

func (s *Store) WithAssetMutation(ctx context.Context, repo domain.RepoID, mutate func(context.Context) error) error {
	return s.withRepositoryWrite(ctx, repo, func(tx pgx.Tx, _ lockedRepositoryUsage) error {
		// Grant, selector and membership updates bump this generation before commit.
		if _, err := tx.Exec(ctx, "SELECT 1 FROM policy_generations WHERE scope_key='rbac' FOR SHARE"); err != nil {
			return domain.Internal("lock effective grants", err)
		}
		return mutate(context.WithValue(ctx, publicationKey{}, publication{s, repo, tx}))
	})
}

func selectedAssets(selection spi.AssetSelection) (string, any, error) {
	switch {
	case selection.Directory != "" && selection.AssetID.IsZero() && selection.ArtifactID.IsZero():
		return "a.path LIKE $2", treeLikeEscape.Replace(selection.Directory+"/") + "%", nil
	case !selection.AssetID.IsZero() && selection.Directory == "" && selection.ArtifactID.IsZero():
		if selection.Standalone {
			return "a.id = $2 AND a.artifact_id IS NULL", selection.AssetID, nil
		}
		return "a.id = $2", selection.AssetID, nil
	case !selection.ArtifactID.IsZero() && selection.Directory == "" && selection.AssetID.IsZero():
		return "a.artifact_id = $2", selection.ArtifactID, nil
	default:
		return "", nil, domain.InvalidInput("invalid asset selection")
	}
}

func (s *Store) WalkSelectedAssets(ctx context.Context, repo domain.RepoID, selection spi.AssetSelection, visit func(spi.SelectedAsset)) error {
	predicate, value, err := selectedAssets(selection)
	if err != nil {
		return err
	}
	rows, err := s.readQueries(ctx).Query(ctx, `
		SELECT a.id, a.path, a.sha256, a.size_bytes, c.namespace, c.name, c.version
		FROM assets a LEFT JOIN artifacts c ON c.id = a.artifact_id AND c.repo_id = a.repo_id
		WHERE a.repo_id = $1 AND `+predicate+` ORDER BY a.path
	`, repo, value)
	if err != nil {
		return domain.Internal("select assets for deletion", err)
	}
	defer rows.Close()
	for rows.Next() {
		var asset spi.SelectedAsset
		var namespace, name, version *string
		if err := rows.Scan(&asset.ID, &asset.Path, &asset.SHA256, &asset.SizeBytes, &namespace, &name, &version); err != nil {
			return domain.Internal("read asset selected for deletion", err)
		}
		if name != nil {
			asset.Coordinate = &spi.Coordinate{Namespace: *namespace, Name: *name, Version: *version}
		}
		visit(asset)
	}
	if err := rows.Err(); err != nil {
		return domain.Internal("iterate assets selected for deletion", err)
	}
	return nil
}

func (s *Store) DeleteSelectedAssets(ctx context.Context, repo domain.RepoID, selection spi.AssetSelection) (int64, error) {
	p, ok := ctx.Value(publicationKey{}).(publication)
	if !ok || p.store != s || p.repo != repo {
		return 0, domain.InvalidState("asset deletion requires a locked repository transaction")
	}
	predicate, value, err := selectedAssets(selection)
	if err != nil {
		return 0, err
	}
	var count int64
	var affected []domain.ArtifactID
	err = p.tx.QueryRow(ctx, `
		WITH removed AS (
			DELETE FROM assets a WHERE a.repo_id = $1 AND `+predicate+` RETURNING artifact_id
		)
		SELECT count(*), array_agg(DISTINCT artifact_id) FILTER (WHERE artifact_id IS NOT NULL) FROM removed
	`, repo, value).Scan(&count, &affected)
	if err != nil {
		return 0, domain.Internal("delete selected assets", err)
	}
	if len(affected) > 0 {
		if _, err := p.tx.Exec(ctx, `
			DELETE FROM artifacts c WHERE c.repo_id=$1 AND c.id=ANY($2::uuid[])
			AND NOT EXISTS (SELECT 1 FROM assets a WHERE a.artifact_id=c.id)
		`, repo, affected); err != nil {
			return 0, domain.Internal("remove empty components", err)
		}
	}
	if count > 0 {
		// UpdatedAt is part of format metadata revision keys. The existing
		// repository trigger also publishes the generation change on commit.
		if _, err := p.tx.Exec(ctx, "UPDATE repositories SET updated_at = clock_timestamp() WHERE id = $1", repo); err != nil {
			return 0, domain.Internal("invalidate repository metadata", err)
		}
	}
	return count, nil
}
