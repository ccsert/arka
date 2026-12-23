package postgres

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

var _ spi.RetentionLibrary = (*Store)(nil)

const definitionColumns = "d.id,d.name,d.version,d.path_prefix,d.protect_only,d.keep_latest,d.max_age_days,d.created_at,d.archived,d.state_revision"

func (s *Store) ListRetentionDefinitions(ctx context.Context) ([]domain.RetentionDefinition, error) {
	return s.retentionDefinitions(ctx, domain.RepoID{})
}

func (s *Store) retentionDefinitions(ctx context.Context, id domain.RepoID) ([]domain.RetentionDefinition, error) {
	var filter *domain.RepoID
	if !id.IsZero() {
		filter = &id
	}
	rows, err := s.readQueries(ctx).Query(ctx, `SELECT `+definitionColumns+`,
    COALESCE(array_agg(b.repo_id ORDER BY b.repo_id) FILTER (WHERE b.repo_id IS NOT NULL),'{}'::uuid[])
    FROM retention_definitions d LEFT JOIN retention_bindings b ON b.definition_id=d.id
    WHERE $1::uuid IS NULL OR b.repo_id=$1 GROUP BY d.id ORDER BY d.name,d.version DESC`, filter)
	if err != nil {
		return nil, domain.Internal("list retention definitions", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.RetentionDefinition, error) {
		var d domain.RetentionDefinition
		var repos []uuid.UUID
		err := row.Scan(&d.ID, &d.Name, &d.Version, &d.PathPrefix, &d.ProtectOnly, &d.KeepLatest, &d.MaxAgeDays, &d.CreatedAt, &d.Archived, &d.StateRevision, &repos)
		for _, r := range repos {
			d.Repositories = append(d.Repositories, domain.RepoID{UUID: r})
		}
		return d, err
	})
	if err != nil {
		return nil, domain.Internal("read retention definitions", err)
	}
	return out, nil
}

func (s *Store) PublishRetentionDefinition(ctx context.Context, d domain.RetentionDefinition) (domain.RetentionDefinition, error) {
	err := s.pool.QueryRow(ctx, `INSERT INTO retention_definitions(id,name,version,path_prefix,protect_only,keep_latest,max_age_days)
    SELECT $1,$2,$3,$4,$5,$6,$7
    WHERE $3::integer=(SELECT COALESCE(max(version),0)+1 FROM retention_definitions WHERE name=$2)
    RETURNING created_at`, d.ID, d.Name, d.Version, d.PathPrefix, d.ProtectOnly, d.KeepLatest, d.MaxAgeDays).Scan(&d.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) || isUniqueViolation(err) {
		return d, domain.Conflict("policy name or version changed; reload the library")
	}
	if err != nil {
		return d, domain.Internal("publish retention definition", err)
	}
	return d, nil
}

// Serialize changes in repository order, just like publication. Reject the
// complete batch if any target is incompatible or its pinned version changed.
func (s *Store) ChangeRetentionBindings(ctx context.Context, c domain.RetentionBindingChange) error {
	ids := slices.Clone(c.Repositories)
	slices.SortFunc(ids, func(a, b domain.RepoID) int { return strings.Compare(a.String(), b.String()) })
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var name string
		var archived bool
		err := tx.QueryRow(ctx, "SELECT name,archived FROM retention_definitions WHERE id=$1 FOR SHARE", c.DefinitionID).Scan(&name, &archived)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.NotFound("retention definition not found")
		}
		if err != nil {
			return domain.Internal("read retention definition", err)
		}
		if archived && !c.Detach {
			return domain.Conflict("restore this archived version before binding")
		}
		for _, id := range ids {
			if err := changeRetentionBinding(ctx, tx, id, name, c); err != nil {
				return err
			}
		}
		return nil
	})
}

func changeRetentionBinding(ctx context.Context, tx pgx.Tx, id domain.RepoID, name string, c domain.RetentionBindingChange) error {
	var kind string
	err := tx.QueryRow(ctx, "SELECT repo_type FROM repositories WHERE id=$1 FOR UPDATE", id).Scan(&kind)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.NotFound("repository not found")
	}
	if err != nil {
		return domain.Internal("lock retention repository", err)
	}
	if kind != string(domain.RepoTypeHosted) {
		return domain.InvalidInput("shared policies require hosted repositories")
	}
	if !c.Detach {
		_, err = tx.Exec(ctx, `INSERT INTO retention_policies(id,repo_id,enabled) VALUES($1,$2,false) ON CONFLICT (repo_id) DO NOTHING`, domain.NewRetentionPolicyID(), id)
		if err != nil {
			return domain.Internal("initialize repository retention", err)
		}
	}
	var active bool
	err = tx.QueryRow(ctx, `SELECT enabled OR manual_only OR COALESCE((combined_rules->>'enabled')::boolean,false)
    FROM retention_policies WHERE repo_id=$1 FOR UPDATE`, id).Scan(&active)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Conflict("repository binding no longer exists")
	}
	if err != nil {
		return domain.Internal("lock retention mode", err)
	}
	if active {
		return domain.Conflict("disable the existing repository policy before binding shared policies")
	}
	var previous domain.RetentionDefinitionID
	err = tx.QueryRow(ctx, `SELECT d.id FROM retention_bindings b JOIN retention_definitions d ON d.id=b.definition_id
    WHERE b.repo_id=$1 AND d.name=$2`, id, name).Scan(&previous)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return domain.Internal("read pinned version", err)
	}
	if c.Detach && previous != c.DefinitionID || !c.Detach && previous != c.PreviousID {
		return domain.Conflict("repository binding changed; reload before editing")
	}
	if !previous.IsZero() {
		_, err = tx.Exec(ctx, "DELETE FROM retention_bindings WHERE repo_id=$1 AND definition_id=$2", id, previous)
		if err != nil {
			return domain.Internal("remove retention binding", err)
		}
	}
	if !c.Detach {
		_, err = tx.Exec(ctx, "INSERT INTO retention_bindings(repo_id,definition_id) VALUES($1,$2)", id, c.DefinitionID)
		if err != nil {
			return domain.Internal("bind retention definition", err)
		}
	}
	_, err = tx.Exec(ctx, `UPDATE retention_policies SET updated_at=GREATEST(clock_timestamp(),updated_at+interval '1 microsecond'),
    shared_schedule=NULL,shared_job=NULL,library_managed=EXISTS(SELECT 1 FROM retention_bindings WHERE repo_id=$1) WHERE repo_id=$1`, id)
	if err != nil {
		return domain.Internal("advance retention binding version", err)
	}
	return nil
}

func (s *Store) SetRetentionArchive(ctx context.Context, id domain.RetentionDefinitionID, archived bool, expected int64) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var revision int64
		err := tx.QueryRow(ctx, "SELECT state_revision FROM retention_definitions WHERE id=$1 FOR UPDATE", id).Scan(&revision)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.NotFound("retention definition not found")
		}
		if err != nil {
			return domain.Internal("lock retention version", err)
		}
		if revision != expected {
			return domain.Conflict("version status changed; reload the library")
		}
		tag, err := tx.Exec(ctx, `UPDATE retention_definitions SET archived=$2,state_revision=state_revision+1
 WHERE id=$1 AND archived<>$2 AND NOT EXISTS(SELECT 1 FROM retention_bindings WHERE definition_id=$1)`, id, archived)
		if err != nil {
			return domain.Internal("change retention archive status", err)
		}
		if tag.RowsAffected() != 1 {
			return domain.Conflict("version already in requested state or still bound")
		}
		return nil
	})
}
