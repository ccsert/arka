package postgres

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/jackc/pgx/v5"
)

var _ spi.GrantBatchStore = (*Store)(nil)

// Lock repositories in a stable order before reading exact assignments.
// The FK on repository_grants makes a concurrent insertion wait even when
// there is no grant row to lock. A selector grant can only be removed by an explicit selector target.
func (s *Store) ReviewRepositoryGrants(ctx context.Context, b domain.GrantBatch, apply bool) ([]domain.GrantReview, error) {
	targets := slices.Clone(b.Targets)
	slices.SortFunc(targets, func(a, b domain.GrantReview) int { return strings.Compare(a.RepoID.String(), b.RepoID.String()) })
	result := make([]domain.GrantReview, 0, len(targets))
	opts := pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}
	lock := ""
	if apply {
		opts = pgx.TxOptions{}
		lock = " FOR UPDATE"
	}
	err := pgx.BeginTxFunc(ctx, s.pool, opts, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id=$1) OR EXISTS(SELECT 1 FROM teams WHERE id=$2)`, b.UserID, b.TeamID).Scan(&exists); err != nil {
			return domain.Internal("check grant subject", err)
		}
		if !exists {
			return domain.NotFound("grant subject not found")
		}
		for _, target := range targets {
			row := domain.GrantReview{RepoID: target.RepoID}
			err := tx.QueryRow(ctx, "SELECT name,format FROM repositories WHERE id=$1"+lock, row.RepoID).Scan(&row.RepoName, &row.Format)
			if errors.Is(err, pgx.ErrNoRows) {
				return domain.NotFound("repository not found")
			}
			if err != nil {
				return domain.Internal("read grant repository", err)
			}
			err = tx.QueryRow(ctx, `SELECT id,permission FROM repository_grants
 WHERE repo_id=$1 AND (user_id=$2 OR team_id=$3) AND path_prefix=$4 AND selector_id IS NOT DISTINCT FROM $5::uuid`+lock,
				row.RepoID, b.UserID, b.TeamID, b.PathPrefix, b.SelectorID).Scan(&row.GrantID, &row.Before)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return domain.Internal("read direct grant", err)
			}
			if apply && (row.GrantID != target.GrantID || row.Before != target.Before) {
				return domain.Conflict("direct grant changed; preview the entire batch again")
			}
			result = append(result, row)
		}
		if err := measureGrantImpact(ctx, tx, b, targets, result, apply); err != nil {
			return err
		}
		if !apply {
			return nil
		}
		for i := range result {
			row := &result[i]
			if row.Before == b.Permission {
				continue
			}
			var err error
			switch {
			case b.Permission == "":
				_, err = tx.Exec(ctx, "DELETE FROM repository_grants WHERE id=$1", row.GrantID)
			case row.GrantID.IsZero():
				row.GrantID = domain.NewGrantID()
				_, err = tx.Exec(ctx, `INSERT INTO repository_grants(id,repo_id,user_id,team_id,path_prefix,permission) VALUES($1,$2,$3,$4,$5,$6)`, row.GrantID, row.RepoID, b.UserID, b.TeamID, b.PathPrefix, b.Permission)
			default:
				_, err = tx.Exec(ctx, "UPDATE repository_grants SET permission=$2 WHERE id=$1", row.GrantID, b.Permission)
			}
			if isUniqueViolation(err) || isForeignKeyViolation(err) {
				return domain.Conflict("grant or subject changed; preview again")
			}
			if err != nil {
				return domain.Internal("apply repository grant batch", err)
			}
		}
		return nil
	})
	return result, err
}

// Estimate the level across the entire target scope. Narrower grants and
// selectors may independently permit individual files. Do not infer their
// coverage from a sample path. Keep this query in the direct-grant transaction.
func measureGrantImpact(ctx context.Context, tx pgx.Tx, b domain.GrantBatch, targets, result []domain.GrantReview, apply bool) error {
	ids := make([]domain.RepoID, len(result))
	for i, r := range result {
		ids[i] = r.RepoID
	}
	rows, err := tx.Query(ctx, `WITH subjects AS (
 SELECT u.id, u.role='admin' OR EXISTS (
 SELECT FROM team_members m JOIN teams t ON t.id=m.team_id WHERE m.user_id=u.id AND t.role='admin') AS elevated
 FROM users u WHERE NOT u.disabled AND (u.id=$1 OR EXISTS (
 SELECT FROM team_members m WHERE m.user_id=u.id AND m.team_id=$2))
), coverage AS (
 SELECT r.id AS repo,u.id AS account,
 greatest(CASE WHEN u.elevated THEN 3 WHEN r.anonymous_read THEN 1 ELSE 0 END,
 coalesce(max(array_position(ARRAY['read','write','admin'],g.permission)) FILTER (WHERE
 (g.path_prefix=$3 AND g.selector_id IS NOT DISTINCT FROM $6::uuid AND (g.user_id=$1 OR g.team_id=$2)) IS NOT TRUE),0)) AS other,
 coalesce(max(array_position(ARRAY['read','write','admin'],g.permission)) FILTER (WHERE
 g.path_prefix=$3 AND g.selector_id IS NOT DISTINCT FROM $6::uuid AND (g.user_id=$1 OR g.team_id=$2)),0) AS direct
 FROM repositories r CROSS JOIN subjects u
 LEFT JOIN repository_grants g ON g.repo_id=r.id AND (g.selector_id IS NULL OR g.selector_id=$6) AND g.path_prefix IN ('',$3)
 AND (g.user_id=u.id OR EXISTS(SELECT FROM team_members m WHERE m.user_id=u.id AND m.team_id=g.team_id))
 WHERE r.id=ANY($4::uuid[]) GROUP BY r.id,u.id,u.elevated
), levels AS (
 SELECT repo,account,greatest(other,direct) AS old_level,
 greatest(other,coalesce(array_position(ARRAY['read','write','admin'],$5::text),0)) AS new_level
 FROM coverage
)
SELECT repo,count(*),count(*) FILTER(WHERE old_level<>new_level),
 count(*) FILTER(WHERE new_level>0),
 bit_xor(hashtextextended(ROW(account,old_level,new_level,(SELECT expression FROM content_selectors WHERE id=$6))::text,0))::text
 FROM levels GROUP BY repo`, b.UserID, b.TeamID, b.PathPrefix, ids, b.Permission, b.SelectorID)
	if err != nil {
		return domain.Internal("estimate grant impact", err)
	}
	defer rows.Close()
	byRepo := make(map[domain.RepoID]*domain.GrantReview, len(result))
	for i := range result {
		result[i].ImpactRevision = "empty"
		byRepo[result[i].RepoID] = &result[i]
	}
	for rows.Next() {
		var row domain.GrantReview
		if err := rows.Scan(&row.RepoID, &row.ActiveAccounts, &row.ChangedAccounts, &row.RemainingAccounts, &row.ImpactRevision); err != nil {
			return domain.Internal("read grant impact", err)
		}
		dst := byRepo[row.RepoID]
		dst.ActiveAccounts, dst.ChangedAccounts, dst.RemainingAccounts, dst.ImpactRevision = row.ActiveAccounts, row.ChangedAccounts, row.RemainingAccounts, row.ImpactRevision
	}
	if err := rows.Err(); err != nil {
		return domain.Internal("read grant impact", err)
	}
	for i, t := range targets {
		if apply && t.ImpactRevision != "" && t.ImpactRevision != result[i].ImpactRevision {
			return domain.Conflict("account coverage changed; preview the batch again")
		}
	}
	return nil
}
