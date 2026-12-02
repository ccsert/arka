package postgres

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func (s *Store) WithBuildWrite(ctx context.Context, repos []domain.RepoID, target domain.RepoID, write func(context.Context) error) error {
	ids := slices.Clone(repos)
	slices.SortFunc(ids, func(a, b domain.RepoID) int { return strings.Compare(a.String(), b.String()) })
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		for _, id := range slices.Compact(ids) {
			var locked domain.RepoID
			err := tx.QueryRow(ctx, "SELECT id FROM repositories WHERE id=$1 FOR NO KEY UPDATE", id).Scan(&locked)
			if errors.Is(err, pgx.ErrNoRows) {
				return domain.NotFound("repository not found")
			}
			if err != nil {
				return domain.Internal("lock build repository", err)
			}
		}
		return write(context.WithValue(ctx, publicationKey{}, publication{s, target, tx}))
	})
}

func (s *Store) InsertBuild(ctx context.Context, b domain.Build) (domain.Build, error) {
	db := s.writeQueries(ctx)
	err := s.readQueries(ctx).QueryRow(ctx, `
		INSERT INTO builds (id,name,number,status,vcs_url,vcs_revision,vcs_branch,ci_url,started_at,created_by,artifact_count,repository_dependency_count)
		VALUES ($1,$2,$3,$4,NULLIF($5,''),NULLIF($6,''),NULLIF($7,''),NULLIF($8,''),$9,$10,$11,$12) RETURNING created_at
	`, b.ID, b.Name, b.Number, b.Status, b.VCSURL, b.VCSRevision, b.VCSBranch, b.CIURL, b.StartedAt, b.CreatedBy,
		b.ArtifactCount, b.RepositoryDependencyCount).Scan(&b.CreatedAt)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return domain.Build{}, domain.Conflict("build name and number already exist")
	}
	if err != nil {
		return domain.Build{}, domain.Internal("create build", err)
	}
	for _, a := range b.Artifacts {
		if _, err := db.Exec(ctx, `
			INSERT INTO build_artifacts (id,build_id,repository_id,asset_id,path,sha256,size_bytes,module_name)
			VALUES (gen_random_uuid(),$1,$2,$3,$4,$5,$6,NULLIF($7,''))
		`, b.ID, a.RepositoryID, a.AssetID, a.Path, a.SHA256, a.SizeBytes, a.ModuleName); err != nil {
			return domain.Build{}, domain.Internal("insert build artifact", err)
		}
	}
	for _, d := range b.Dependencies {
		if _, err := db.Exec(ctx, `
			INSERT INTO build_dependencies (id,build_id,repository_id,path,sha256,scope,module_name)
			VALUES (gen_random_uuid(),$1,$2,$3,$4,NULLIF($5,''),NULLIF($6,''))
		`, b.ID, d.RepositoryID, d.Path, d.SHA256, d.Scope, d.ModuleName); err != nil {
			return domain.Build{}, domain.Internal("insert build dependency", err)
		}
	}
	for _, e := range b.Properties {
		if _, err := db.Exec(ctx, "INSERT INTO build_properties (build_id,prop_key,prop_value) VALUES ($1,$2,$3)", b.ID, e.Key, e.Value); err != nil {
			return domain.Build{}, domain.Internal("insert build property", err)
		}
	}
	return b, nil
}

const buildColumns = "id,name,number,status,COALESCE(vcs_url,''),COALESCE(vcs_revision,''),COALESCE(vcs_branch,''),COALESCE(ci_url,''),started_at,created_by,created_at,artifact_count,repository_dependency_count"
const promotionColumns = "id,build_id,source_repository_id,target_repository_id,status,COALESCE(comment,''),promoted_count,skipped_count,promoted_by,created_at"

func scanBuild(row pgx.Row) (b domain.Build, err error) {
	err = row.Scan(&b.ID, &b.Name, &b.Number, &b.Status, &b.VCSURL, &b.VCSRevision, &b.VCSBranch, &b.CIURL,
		&b.StartedAt, &b.CreatedBy, &b.CreatedAt, &b.ArtifactCount, &b.RepositoryDependencyCount)
	return
}

func scanBuildPromotion(row pgx.Row) (p domain.BuildPromotion, err error) {
	err = row.Scan(&p.ID, &p.BuildID, &p.SourceRepositoryID, &p.TargetRepositoryID, &p.Status, &p.Comment,
		&p.PromotedCount, &p.SkippedCount, &p.PromotedBy, &p.CreatedAt)
	return
}

func (s *Store) GetBuild(ctx context.Context, id domain.BuildID, lock bool) (domain.Build, error) {
	sql := "SELECT " + buildColumns + " FROM builds WHERE id=$1"
	if lock {
		sql += " FOR UPDATE"
	}
	b, err := scanBuild(s.readQueries(ctx).QueryRow(ctx, sql, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return b, domain.NotFound("build not found")
	}
	if err != nil {
		return b, domain.Internal("read build", err)
	}
	err = s.loadBuildLineage(ctx, &b, true)
	return b, err
}

// Read a bounded keyset window so callers can paginate after path-level authorization.
func (s *Store) ListBuildsAfter(ctx context.Context, filter domain.BuildFilter, after domain.BuildPosition, limit int) ([]domain.Build, error) {
	q := assetSearchSQL{}
	var conditions []string
	if filter.Name != "" {
		conditions = append(conditions, "b.name="+q.arg(filter.Name))
	}
	if !after.ID.IsZero() {
		conditions = append(conditions, "(b.created_at,b.id)<("+q.arg(after.CreatedAt)+","+q.arg(after.ID)+")")
	}
	conditions = append(conditions, propertyPredicates(filter.Properties, "build_properties", "build_id", "b.id", q.arg)...)
	sql := "SELECT " + buildColumns + " FROM builds b"
	if len(conditions) > 0 {
		sql += " WHERE " + strings.Join(conditions, " AND ")
	}
	sql += " ORDER BY created_at DESC,id DESC LIMIT " + q.arg(limit)
	rows, err := s.readQueries(ctx).Query(ctx, sql, q.args...)
	if err != nil {
		return nil, domain.Internal("list builds", err)
	}
	builds, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Build, error) { return scanBuild(row) })
	if err != nil {
		return nil, domain.Internal("read build list", err)
	}
	for i := range builds {
		if err := s.loadBuildLineage(ctx, &builds[i], false); err != nil {
			return nil, err
		}
	}
	return builds, nil
}

func (s *Store) loadBuildLineage(ctx context.Context, b *domain.Build, detail bool) error {
	db := s.readQueries(ctx)
	rows, err := db.Query(ctx, `SELECT repository_id,asset_id,path,sha256,size_bytes,COALESCE(module_name,'')
		FROM build_artifacts WHERE build_id=$1 ORDER BY repository_id,path`, b.ID)
	if err != nil {
		return domain.Internal("read build artifacts", err)
	}
	b.Artifacts, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (a domain.BuildArtifact, err error) {
		err = row.Scan(&a.RepositoryID, &a.AssetID, &a.Path, &a.SHA256, &a.SizeBytes, &a.ModuleName)
		return
	})
	if err != nil {
		return domain.Internal("scan build artifacts", err)
	}
	rows, err = db.Query(ctx, `SELECT repository_id,path,sha256,COALESCE(scope,''),COALESCE(module_name,'')
		FROM build_dependencies WHERE build_id=$1 ORDER BY path,id`, b.ID)
	if err != nil {
		return domain.Internal("read build dependencies", err)
	}
	b.Dependencies, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (d domain.BuildDependency, err error) {
		err = row.Scan(&d.RepositoryID, &d.Path, &d.SHA256, &d.Scope, &d.ModuleName)
		return
	})
	if err != nil {
		return domain.Internal("scan build dependencies", err)
	}
	rows, err = db.Query(ctx, "SELECT "+promotionColumns+" FROM build_promotions WHERE build_id=$1 ORDER BY created_at,id", b.ID)
	if err != nil {
		return domain.Internal("read build promotions", err)
	}
	b.Promotions, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.BuildPromotion, error) { return scanBuildPromotion(row) })
	if err != nil {
		return domain.Internal("scan build promotions", err)
	}
	if detail {
		b.Properties, err = readProperties(ctx, db, "SELECT prop_key,prop_value FROM build_properties WHERE build_id=$1 ORDER BY prop_key", b.ID)
	}
	return err
}

func (s *Store) DeleteBuild(ctx context.Context, id domain.BuildID) error {
	_, err := s.writeQueries(ctx).Exec(ctx, "DELETE FROM builds WHERE id=$1", id)
	if err != nil {
		return domain.Internal("delete build", err)
	}
	return nil
}

func (s *Store) InsertBuildPromotion(ctx context.Context, p domain.BuildPromotion) (domain.BuildPromotion, error) {
	saved, err := scanBuildPromotion(s.readQueries(ctx).QueryRow(ctx, `
		INSERT INTO build_promotions (id,build_id,source_repository_id,target_repository_id,status,comment,promoted_count,skipped_count,promoted_by)
		VALUES ($1,$2,$3,$4,$5,NULLIF($6,''),$7,$8,$9) RETURNING `+promotionColumns,
		p.ID, p.BuildID, p.SourceRepositoryID, p.TargetRepositoryID, p.Status, p.Comment, p.PromotedCount, p.SkippedCount, p.PromotedBy))
	if err != nil {
		return saved, domain.Internal("record build promotion", err)
	}
	return saved, nil
}
