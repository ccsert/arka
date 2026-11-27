package postgres

import (
	"context"
	"errors"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/jackc/pgx/v5"
)

const ruleColumns = "id,name,description,mode,matchers,created_at,updated_at"

func scanRule(row pgx.Row) (domain.RoutingRule, error) {
	var r domain.RoutingRule
	err := row.Scan(&r.ID, &r.Name, &r.Description, &r.Mode, &r.Matchers, &r.CreatedAt, &r.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		err = domain.NotFound("routing rule not found")
	}
	if isUniqueViolation(err) {
		err = domain.Conflict("routing rule name already exists")
	}
	return r, err
}
func (s *Store) ListRoutingRules(ctx context.Context) ([]domain.RoutingRule, error) {
	rows, err := s.readQueries(ctx).Query(ctx, "SELECT "+ruleColumns+" FROM routing_rules ORDER BY name")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.RoutingRule, error) { return scanRule(row) })
}
func (s *Store) GetRoutingRule(ctx context.Context, id domain.RoutingRuleID) (domain.RoutingRule, error) {
	return scanRule(s.readQueries(ctx).QueryRow(ctx, "SELECT "+ruleColumns+" FROM routing_rules WHERE id=$1", id))
}
func (s *Store) SaveRoutingRule(ctx context.Context, r domain.RoutingRule) (domain.RoutingRule, error) {
	query := "UPDATE routing_rules SET name=$2,description=$3,mode=$4,matchers=$5,updated_at=now() WHERE id=$1"
	if r.ID.IsZero() {
		r.ID = domain.NewRoutingRuleID()
		query = "INSERT INTO routing_rules(id,name,description,mode,matchers) VALUES($1,$2,$3,$4,$5)"
	}
	return scanRule(s.pool.QueryRow(ctx, query+" RETURNING "+ruleColumns, r.ID, r.Name, r.Description, r.Mode, r.Matchers))
}
func (s *Store) DeleteRoutingRule(ctx context.Context, id domain.RoutingRuleID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var locked domain.RoutingRuleID
		err := tx.QueryRow(ctx, "SELECT id FROM routing_rules WHERE id=$1 FOR UPDATE", id).Scan(&locked)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.NotFound("routing rule not found")
		}
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, "SELECT name FROM repositories WHERE routing_rule_id=$1 ORDER BY name", id)
		if err != nil {
			return err
		}
		names, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		if len(names) > 0 {
			problem := domain.Conflict("routing rule is used by repositories: " + strings.Join(names, ", "))
			problem.References = names
			return problem
		}
		_, err = tx.Exec(ctx, "DELETE FROM routing_rules WHERE id=$1", id)
		return err
	})
}

// Read the binding and authoritative revision in the same statement even when
// no rule is bound. A missed notification never turns a stale allow into a hit.
func (s *Store) RoutingBinding(ctx context.Context, id domain.RepoID) (*domain.RoutingRuleID, int64, error) {
	var rule *domain.RoutingRuleID
	var gen int64
	err := s.readQueries(ctx).QueryRow(ctx, `SELECT routing_rule_id,COALESCE((SELECT generation FROM policy_generations WHERE scope_key='routing_rules'),0) FROM repositories WHERE id=$1`, id).Scan(&rule, &gen)
	if errors.Is(err, pgx.ErrNoRows) {
		err = domain.NotFound("repository not found")
	}
	return rule, gen, err
}
