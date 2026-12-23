package postgres

import (
	"context"
	"errors"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/jackc/pgx/v5"
)

var _ spi.ReportSettingsStore = (*Store)(nil)

func (s *Store) ReportSettings(ctx context.Context, repo domain.RepoID, user domain.UserID, admin bool) (domain.ReportSettings, error) {
	var prefs domain.ReportSettings
	q := s.readQueries(ctx)
	err := q.QueryRow(ctx, `SELECT revision,home,favorites FROM report_preferences WHERE repo_id=$1 AND user_id=$2`, repo, user).Scan(&prefs.Revision, &prefs.Home, &prefs.Favorites)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return prefs, domain.Internal("read report preferences", err)
	}
	rows, err := q.Query(ctx, `SELECT t.id,t.name,h.path,h.revision FROM team_report_homes h JOIN teams t ON t.id=h.team_id
 WHERE h.repo_id=$1 AND ($3 OR (h.path<>'' AND EXISTS (
 SELECT FROM team_members m WHERE m.team_id=h.team_id AND m.user_id=$2))) ORDER BY t.name`, repo, user, admin)
	if err != nil {
		return prefs, domain.Internal("read team homes", err)
	}
	prefs.Teams, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.TeamHome, error) {
		var h domain.TeamHome
		err := row.Scan(&h.TeamID, &h.Name, &h.Path, &h.Revision)
		return h, err
	})
	return prefs, err
}

func (s *Store) ReportSizes(ctx context.Context, repo domain.RepoID, paths []string) (map[string]int64, error) {
	sizes := make(map[string]int64)
	if len(paths) == 0 {
		return sizes, nil
	}
	rows, err := s.readQueries(ctx).Query(ctx, `SELECT path,size_bytes FROM assets WHERE repo_id=$1 AND path=ANY($2::text[])`, repo, paths)
	if err != nil {
		return nil, domain.Internal("read report metadata", err)
	}
	defer rows.Close()
	for rows.Next() {
		var path string
		var size int64
		if err := rows.Scan(&path, &size); err != nil {
			return nil, domain.Internal("read report size", err)
		}
		sizes[path] = size
	}
	return sizes, rows.Err()
}

func (s *Store) SaveReportSettings(ctx context.Context, repo domain.RepoID, user domain.UserID, p domain.ReportSettings) error {
	if p.Favorites == nil {
		p.Favorites = []string{}
	}
	query := `INSERT INTO report_preferences(repo_id,user_id,home,favorites) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING`
	args := []any{repo, user, p.Home, p.Favorites}
	if p.Revision != 0 {
		query = `UPDATE report_preferences SET home=$3,favorites=$4,revision=revision+1 WHERE repo_id=$1 AND user_id=$2 AND revision=$5`
		args = append(args, p.Revision)
	}
	tag, err := s.pool.Exec(ctx, query, args...)
	if err != nil {
		return domain.Internal("save report preferences", err)
	}
	if tag.RowsAffected() != 1 {
		return domain.Conflict("report preferences changed; refresh before editing")
	}
	return nil
}

func (s *Store) SaveTeamHome(ctx context.Context, repo domain.RepoID, h domain.TeamHome) error {
	// Keep cleared rows to prevent an older edit from recreating a removed home.
	query := `INSERT INTO team_report_homes(repo_id,team_id,path) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`
	args := []any{repo, h.TeamID, h.Path}
	if h.Revision != 0 {
		query = `UPDATE team_report_homes SET path=$3,revision=revision+1 WHERE repo_id=$1 AND team_id=$2 AND revision=$4`
		args = append(args, h.Revision)
	}
	tag, err := s.pool.Exec(ctx, query, args...)
	if isForeignKeyViolation(err) {
		return domain.NotFound("team or repository not found")
	}
	if err != nil {
		return domain.Internal("save team home", err)
	}
	if tag.RowsAffected() != 1 {
		return domain.Conflict("team home changed; refresh before editing")
	}
	return nil
}
