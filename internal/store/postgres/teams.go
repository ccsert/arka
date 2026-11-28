package postgres

import (
	"context"
	"errors"

	"github.com/ccsert/arka/internal/domain"
	"github.com/jackc/pgx/v5"
)

const teamColumns = "t.id, t.name, t.description, t.role, t.external_groups, t.created_at, t.updated_at, t.capabilities"
const teamCount = "(SELECT COUNT(*) FROM team_members WHERE team_id = t.id)"

func scanTeam(row pgx.Row) (domain.Team, error) {
	var t domain.Team
	err := row.Scan(&t.ID, &t.Name, &t.Description, &t.Role, &t.ExternalGroups, &t.CreatedAt, &t.UpdatedAt, &t.Capabilities, &t.MemberCount)
	return t, err
}

func teamResult(row pgx.Row) (domain.Team, error) {
	t, err := scanTeam(row)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return t, domain.NotFound("team not found")
	case isUniqueViolation(err):
		return t, domain.Conflict("team name already exists")
	case err != nil:
		return t, domain.Internal("load or save team", err)
	default:
		return t, nil
	}
}

func (s *Store) CreateTeam(ctx context.Context, t domain.Team) (domain.Team, error) {
	if t.ID.IsZero() {
		t.ID = domain.NewTeamID()
	}
	return teamResult(s.pool.QueryRow(ctx, `
		INSERT INTO teams AS t (id, name, description, role, external_groups,capabilities)
		VALUES ($1, $2, $3, COALESCE(NULLIF($4, ''), 'member'), COALESCE($5::text[], '{}'),COALESCE($6::text[],'{}'))
		RETURNING `+teamColumns+`, 0`, t.ID, t.Name, t.Description, t.Role, t.ExternalGroups, t.Capabilities))
}

func (s *Store) GetTeam(ctx context.Context, id domain.TeamID) (domain.Team, error) {
	return teamResult(s.pool.QueryRow(ctx, "SELECT "+teamColumns+", "+teamCount+" FROM teams t WHERE t.id = $1", id))
}

func (s *Store) GetTeamByName(ctx context.Context, name string) (domain.Team, error) {
	return teamResult(s.pool.QueryRow(ctx, "SELECT "+teamColumns+", "+teamCount+" FROM teams t WHERE t.name = $1", name))
}

func (s *Store) ListTeams(ctx context.Context) ([]domain.Team, error) {
	return queryTeams(ctx, s.pool, "", nil)
}

func (s *Store) ListUserTeams(ctx context.Context, id domain.UserID) ([]domain.Team, error) {
	return queryTeams(ctx, s.readQueries(ctx), "JOIN team_members m ON m.team_id = t.id WHERE m.user_id = $1", []any{id})
}

type teamQuerier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

func queryTeams(ctx context.Context, q teamQuerier, join string, args []any) ([]domain.Team, error) {
	rows, err := q.Query(ctx, "SELECT "+teamColumns+", "+teamCount+" FROM teams t "+join+" ORDER BY t.name", args...)
	if err != nil {
		return nil, domain.Internal("list teams", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Team, error) { return scanTeam(row) })
}

func (s *Store) UpdateTeam(ctx context.Context, t domain.Team) (domain.Team, error) {
	return teamResult(s.pool.QueryRow(ctx, `
		UPDATE teams AS t SET name = $2, description = $3, role = $4, external_groups = COALESCE($5::text[], '{}'),capabilities=COALESCE($6::text[],'{}'), updated_at = NOW()
		WHERE t.id = $1 RETURNING `+teamColumns+", "+teamCount, t.ID, t.Name, t.Description, t.Role, t.ExternalGroups, t.Capabilities))
}

func (s *Store) DeleteTeam(ctx context.Context, id domain.TeamID) error {
	tag, err := s.pool.Exec(ctx, "DELETE FROM teams WHERE id = $1", id)
	if err != nil {
		return domain.Internal("delete team", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.NotFound("team not found")
	}
	return nil
}

func (s *Store) ListTeamMembers(ctx context.Context, id domain.TeamID) ([]domain.TeamMember, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT m.team_id, m.user_id, u.username, u.display_name, u.email, u.role, m.source, m.created_at
		FROM team_members m JOIN users u ON u.id = m.user_id WHERE m.team_id = $1 ORDER BY u.username`, id)
	if err != nil {
		return nil, domain.Internal("list team members", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.TeamMember, error) {
		var m domain.TeamMember
		err := row.Scan(&m.TeamID, &m.UserID, &m.Username, &m.DisplayName, &m.Email, &m.UserRole, &m.Source, &m.CreatedAt)
		return m, err
	})
}

func (s *Store) AddTeamMember(ctx context.Context, team domain.TeamID, user domain.UserID, source string) error {
	if source != "manual" && source != "ldap" && source != "oidc" {
		return domain.InvalidInput("invalid membership source")
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO team_members (team_id, user_id, source) VALUES ($1, $2, $3)
		ON CONFLICT (team_id, user_id) DO UPDATE SET source = EXCLUDED.source WHERE EXCLUDED.source = 'manual'`, team, user, source)
	if isForeignKeyViolation(err) {
		return domain.NotFound("team or user not found")
	}
	if err != nil {
		return domain.Internal("add team member", err)
	}
	return nil
}

func (s *Store) RemoveTeamMember(ctx context.Context, team domain.TeamID, user domain.UserID) error {
	_, err := s.pool.Exec(ctx, "DELETE FROM team_members WHERE team_id = $1 AND user_id = $2", team, user)
	if err != nil {
		return domain.Internal("remove team member", err)
	}
	return nil
}

func (s *Store) SyncExternalTeamMemberships(ctx context.Context, user domain.UserID, source string, groups []string) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var locked domain.UserID
		if err := tx.QueryRow(ctx, "SELECT id FROM users WHERE id = $1 AND NOT disabled FOR UPDATE", user).Scan(&locked); err != nil {
			return err
		}
		return syncExternalTeams(ctx, tx, user, source, groups)
	})
	if err != nil {
		return domain.Internal("sync external team memberships", err)
	}
	return nil
}

func syncExternalTeams(ctx context.Context, tx pgx.Tx, user domain.UserID, source string, groups []string) error {
	if source != "ldap" && source != "oidc" {
		return domain.InvalidInput("invalid external membership source")
	}
	rows, err := tx.Query(ctx, "SELECT id, external_groups FROM teams WHERE cardinality(external_groups) > 0")
	if err != nil {
		return err
	}
	teams, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Team, error) {
		var t domain.Team
		err := row.Scan(&t.ID, &t.ExternalGroups)
		return t, err
	})
	if err != nil {
		return err
	}
	matched := []string{}
	for _, team := range teams {
		if domain.ExternalGroupsMatch(team.ExternalGroups, groups) {
			matched = append(matched, team.ID.String())
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM team_members WHERE user_id = $1 AND source = $2
		AND NOT (team_id::text = ANY($3::text[]))`, user, source, matched); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO team_members (team_id, user_id, source)
		SELECT id, $1, $2 FROM teams WHERE id::text = ANY($3::text[])
		ON CONFLICT (team_id, user_id) DO NOTHING`, user, source, matched)
	return err
}

func (s *Store) UserCapabilities(ctx context.Context, user domain.UserID) ([]string, error) {
	rows, err := s.readQueries(ctx).Query(ctx, `SELECT DISTINCT cap FROM team_members m JOIN teams t ON t.id=m.team_id JOIN users u ON u.id=m.user_id CROSS JOIN LATERAL unnest(t.capabilities) cap WHERE m.user_id=$1 AND NOT u.disabled AND cap=ANY($2::text[]) ORDER BY cap`, user, domain.PlatformCapabilities())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
