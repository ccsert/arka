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
// there is no grant row to lock. Never replace selector or inherited grants.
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
 WHERE repo_id=$1 AND (user_id=$2 OR team_id=$3) AND path_prefix=$4 AND selector_id IS NULL`+lock,
				row.RepoID, b.UserID, b.TeamID, b.PathPrefix).Scan(&row.GrantID, &row.Before)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return domain.Internal("read direct grant", err)
			}
			if apply && (row.GrantID != target.GrantID || row.Before != target.Before) {
				return domain.Conflict("direct grant changed; preview the entire batch again")
			}
			result = append(result, row)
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
