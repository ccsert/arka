package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const unloadedNexusPassword = "arka-migration-password-reset-required"
const existingCutoverAdmin = "preexisting target administrator and credentials retained"

func migrationEntityID(scope uuid.UUID, kind, key string) uuid.UUID {
	return uuid.NewSHA1(scope, []byte(kind+"\x00"+key))
}

func migrationEntityName(job domain.MigrationJobID, key string) string {
	// Keep stable names without assuming Nexus and Arka name constraints match.
	return "nexus-" + migrationEntityID(job.UUID, "name", key).String()
}

func (s *Store) ApplyMigrationGovernance(ctx context.Context, state spi.MigrationCutoverState, plan spi.MigrationCutoverPlan) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.Internal("begin governance migration", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext('arka_migration_governance'))"); err != nil {
		return domain.Internal("lock migration governance", err)
	}
	if _, err := tx.Exec(ctx, "SELECT 1 FROM repositories WHERE id=$1 FOR UPDATE", state.Job.TargetRepoID); err != nil {
		return domain.Internal("lock migration target", err)
	}

	// Reconcile the previous managed projection even when the source export
	// becomes unreadable. No previously imported access survives a bad export.
	if _, err := tx.Exec(ctx, `DELETE FROM repository_grants g USING migration_cutover_grants m
		WHERE g.id=m.grant_id AND m.job_id=$1`, state.Job.ID); err != nil {
		return domain.Internal("clear managed migration grants", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM team_members m USING migration_cutover_teams t
		WHERE m.team_id=t.team_id AND t.job_id=$1`, state.Job.ID); err != nil {
		return domain.Internal("clear migrated role membership", err)
	}
	// Preserve previous diagnostics as retired rows until the source explicitly
	// supplies the item again. An unreadable export gets its own blocker.
	if _, err := tx.Exec(ctx, `UPDATE migration_reconciliation SET status='skipped',reason='no longer present in scope',
		expression='',revision=$2 WHERE job_id=$1 AND kind<>'asset' AND item_key NOT IN ('inventory','write_policy')`,
		state.Job.ID, state.Revision); err != nil {
		return domain.Internal("retire stale migration governance items", err)
	}
	for _, item := range plan.Items {
		if err := recordMigrationItem(ctx, tx, state, item, false); err != nil {
			return err
		}
	}
	if plan.RepositoryValid {
		if err := applyMigrationRouting(ctx, tx, state, plan.Routing); err != nil {
			return err
		}
	}
	if plan.RepositoryValid && plan.SecurityReadable {
		if err := applyMigrationSecurity(ctx, tx, state, plan); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Internal("commit migration governance", err)
	}
	return nil
}

func applyMigrationRouting(ctx context.Context, tx pgx.Tx, state spi.MigrationCutoverState, rule *domain.RoutingRule) error {
	const setup = "routing_binding"
	item := spi.MigrationItem{Kind: spi.MigrationRepository, Key: setup, Status: spi.MigrationSucceeded}
	var current *domain.RoutingRuleID
	if err := tx.QueryRow(ctx, "SELECT routing_rule_id FROM repositories WHERE id=$1", state.Job.TargetRepoID).Scan(&current); err != nil {
		return domain.Internal("read migration routing binding", err)
	}
	owned := domain.RoutingRuleID{UUID: migrationEntityID(state.Job.ID.UUID, "routing", setup)}
	if current != nil && *current != owned {
		item.Status, item.Reason = spi.MigrationBlocked, "target has a routing binding outside this migration"
	} else if rule != nil {
		var shared bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM repositories WHERE routing_rule_id=$1 AND id<>$2)`,
			owned, state.Job.TargetRepoID).Scan(&shared); err != nil {
			return domain.Internal("check migrated routing rule ownership", err)
		}
		if shared {
			item.Status, item.Reason = spi.MigrationBlocked, "migrated routing rule is also used by an unrelated repository"
			return recordMigrationItem(ctx, tx, state, item, false)
		}
		matchers, err := json.Marshal(rule.Matchers)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `WITH saved AS (
			INSERT INTO routing_rules(id,name,description,mode,matchers) VALUES($1,$2,$3,$4,$5)
			ON CONFLICT(id) DO UPDATE SET description=$3,mode=$4,matchers=$5,updated_at=now() RETURNING id)
			INSERT INTO migration_cutover_routing(rule_id) SELECT id FROM saved ON CONFLICT DO NOTHING`,
			owned, migrationEntityName(state.Job.ID, setup), rule.Description, rule.Mode, matchers); err != nil {
			return domain.Internal("save migration routing rule", err)
		}
		if _, err := tx.Exec(ctx, "UPDATE repositories SET routing_rule_id=$2 WHERE id=$1 AND routing_rule_id IS DISTINCT FROM $2",
			state.Job.TargetRepoID, owned); err != nil {
			return domain.Internal("bind migration routing rule", err)
		}
	} else if current != nil {
		if _, err := tx.Exec(ctx, "UPDATE repositories SET routing_rule_id=NULL WHERE id=$1", state.Job.TargetRepoID); err != nil {
			return domain.Internal("clear migration routing binding", err)
		}
	}
	return recordMigrationItem(ctx, tx, state, item, false)
}

func (s *Store) RoutingRulesWithDecodedQuery(ctx context.Context) ([]domain.RoutingRuleID, error) {
	rows, err := s.readQueries(ctx).Query(ctx, "SELECT rule_id FROM migration_cutover_routing")
	if err != nil {
		return nil, domain.Internal("list routing query policies", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[domain.RoutingRuleID])
}

func applyMigrationSecurity(ctx context.Context, tx pgx.Tx, state spi.MigrationCutoverState, plan spi.MigrationCutoverPlan) error {
	item := spi.MigrationItem{Kind: spi.MigrationRepository, Key: "access_boundary", Status: spi.MigrationSucceeded}
	var unowned bool
	if err := tx.QueryRow(ctx, `SELECT anonymous_read OR EXISTS(SELECT 1 FROM repository_grants WHERE repo_id=r.id)
		FROM repositories r WHERE r.id=$1`, state.Job.TargetRepoID).Scan(&unowned); err != nil {
		return domain.Internal("check target grant boundary", err)
	}
	if unowned {
		item.Status, item.Reason = spi.MigrationBlocked, "target has anonymous access or repository grants outside this migration"
		return recordMigrationItem(ctx, tx, state, item, false)
	}
	if err := recordMigrationItem(ctx, tx, state, item, false); err != nil {
		return err
	}
	users := make(map[string]domain.UserID, len(plan.Users))
	for _, u := range plan.Users {
		id, item, err := applyMigrationUser(ctx, tx, state, u)
		if err != nil {
			return err
		}
		if !id.IsZero() {
			users[u.Key] = id
		}
		if err := recordMigrationItem(ctx, tx, state, item, false); err != nil {
			return err
		}
	}
	selectors := make(map[string]domain.SelectorID, len(plan.Selectors))
	for _, sel := range plan.Selectors {
		id := domain.SelectorID{UUID: migrationEntityID(state.Job.ID.UUID, "selector", sel.Name)}
		if _, err := tx.Exec(ctx, "SELECT id FROM content_selectors WHERE id=$1 FOR UPDATE", id); err != nil {
			return domain.Internal("lock migrated content selector", err)
		}
		var shared bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM repository_grants WHERE selector_id=$1)", id).Scan(&shared); err != nil {
			return domain.Internal("check migrated selector ownership", err)
		}
		if shared {
			item := spi.MigrationItem{Kind: spi.MigrationSelector, Key: sel.Name, Status: spi.MigrationBlocked,
				Reason: "migrated selector is also used by an unmanaged grant"}
			if err := recordMigrationItem(ctx, tx, state, item, false); err != nil {
				return err
			}
			continue
		}
		if _, err := tx.Exec(ctx, `INSERT INTO content_selectors(id,name,description,expression) VALUES($1,$2,$3,$4)
			ON CONFLICT(id) DO UPDATE SET description=$3,expression=$4,updated_at=now()`,
			id, migrationEntityName(state.Job.ID, "selector:"+sel.Name), sel.Description, sel.Expression); err != nil {
			return domain.Internal("save migrated content selector", err)
		}
		selectors[sel.Name] = id
	}
	for _, team := range plan.Teams {
		if err := applyMigrationTeam(ctx, tx, state, team, users, selectors); err != nil {
			return err
		}
	}
	return nil
}

func applyMigrationUser(ctx context.Context, tx pgx.Tx, state spi.MigrationCutoverState, u spi.MigrationCutoverUser) (domain.UserID, spi.MigrationItem, error) {
	item := spi.MigrationItem{Kind: spi.MigrationUser, Key: u.Key, Status: spi.MigrationSucceeded}
	if u.RequireExistingAdministrator {
		var verified bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE username=$1 AND role='admin'
			AND NOT disabled AND btrim(password_hash) <> '' AND password_hash <> $2)`,
			u.Key, unloadedNexusPassword).Scan(&verified); err != nil {
			return domain.UserID{}, item, domain.Internal("check existing target administrator", err)
		}
		if verified {
			item.Reason = existingCutoverAdmin
		} else {
			item.Status, item.Reason = spi.MigrationManual, "no equivalent preexisting active local administrator on target"
		}
		return domain.UserID{}, item, nil
	}
	id := domain.UserID{UUID: migrationEntityID(state.Job.SourceID.UUID, "user", u.Key)}
	if _, err := tx.Exec(ctx, `INSERT INTO users(id,username,display_name,email,role,password_hash,disabled)
		VALUES($1,$2,$3,$4,'member',$5,$6) ON CONFLICT(username) DO NOTHING`,
		id, u.Key, u.DisplayName, u.Email, unloadedNexusPassword, u.Disabled); err != nil {
		return domain.UserID{}, item, domain.Internal("create migrated user", err)
	}
	var storedID domain.UserID
	var role domain.Role
	var password string
	var disabled bool
	if err := tx.QueryRow(ctx, "SELECT id,role,password_hash,disabled FROM users WHERE username=$1 FOR UPDATE", u.Key).
		Scan(&storedID, &role, &password, &disabled); err != nil {
		return domain.UserID{}, item, domain.Internal("read migrated user", err)
	}
	if storedID != id || role != domain.RoleMember {
		item.Status, item.Reason = spi.MigrationManual, "target username is owned by another account or has a different role"
		return domain.UserID{}, item, nil
	}
	if disabled && !u.Disabled {
		item.Status, item.Reason = spi.MigrationManual, "target account is disabled and requires explicit reactivation"
		return domain.UserID{}, item, nil
	}
	if _, err := tx.Exec(ctx, `UPDATE users SET display_name=$2,email=$3,disabled=$4,updated_at=now()
		WHERE id=$1 AND (display_name,email,disabled) IS DISTINCT FROM ($2,$3,$4)`,
		id, u.DisplayName, u.Email, u.Disabled); err != nil {
		return domain.UserID{}, item, domain.Internal("update migrated user profile", err)
	}
	if !u.Disabled && (password == unloadedNexusPassword || strings.TrimSpace(password) == "") {
		item.Status, item.Reason = spi.MigrationManual, "provision an Arka credential for this migrated user and synchronize again"
	}
	return id, item, nil
}

func applyMigrationTeam(ctx context.Context, tx pgx.Tx, state spi.MigrationCutoverState, team spi.MigrationCutoverTeam, users map[string]domain.UserID, selectors map[string]domain.SelectorID) error {
	id := domain.TeamID{UUID: migrationEntityID(state.Job.ID.UUID, "team", team.Key)}
	if _, err := tx.Exec(ctx, `WITH created AS (
		INSERT INTO teams(id,name,description) VALUES($1,$2,$3) ON CONFLICT DO NOTHING RETURNING id)
		INSERT INTO migration_cutover_teams(job_id,team_id) SELECT $4,id FROM created`,
		id, migrationEntityName(state.Job.ID, "team:"+team.Key), "Migrated Nexus role "+team.Key, state.Job.ID); err != nil {
		return domain.Internal("create migrated role team", err)
	}
	var safe bool
	err := tx.QueryRow(ctx, `SELECT t.role='member' AND cardinality(t.capabilities)=0 AND cardinality(t.external_groups)=0
		AND NOT EXISTS(SELECT 1 FROM repository_grants WHERE team_id=t.id)
		FROM teams t JOIN migration_cutover_teams m ON m.team_id=t.id WHERE t.id=$1 AND m.job_id=$2 FOR UPDATE OF t`,
		id, state.Job.ID).Scan(&safe)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return domain.Internal("check migrated role team", err)
	}
	item := spi.MigrationItem{Kind: spi.MigrationRole, Key: team.Key, Status: spi.MigrationSucceeded}
	if !safe {
		item.Status, item.Reason = spi.MigrationBlocked, "target role team conflicts with unmanaged access or capabilities"
		return recordMigrationItem(ctx, tx, state, item, false)
	}
	for _, grant := range team.Grants {
		if grant.Selector != "" {
			if _, ok := selectors[grant.Selector]; !ok {
				item.Status, item.Reason = spi.MigrationBlocked, "migrated role references a selector with conflicting ownership"
				return recordMigrationItem(ctx, tx, state, item, false)
			}
		}
	}
	for _, grant := range team.Grants {
		var selectorID *domain.SelectorID
		if grant.Selector != "" {
			found := selectors[grant.Selector]
			selectorID = &found
		}
		grantID := domain.NewGrantID()
		if _, err := tx.Exec(ctx, `WITH created AS (
			INSERT INTO repository_grants(id,team_id,repo_id,permission,selector_id) VALUES($1,$2,$3,$4,$5) RETURNING id)
			INSERT INTO migration_cutover_grants(job_id,grant_id) SELECT $6,id FROM created`,
			grantID, id, state.Job.TargetRepoID, grant.Permission, selectorID, state.Job.ID); err != nil {
			return domain.Internal("save migrated role grant", err)
		}
	}
	for _, key := range team.Members {
		user, exists := users[key]
		if !exists {
			item.Status, item.Reason = spi.MigrationManual, "one or more role members require manual account mapping"
			continue
		}
		if _, err := tx.Exec(ctx, "INSERT INTO team_members(team_id,user_id) VALUES($1,$2)", id, user); err != nil {
			return domain.Internal("save migrated role membership", err)
		}
	}
	return recordMigrationItem(ctx, tx, state, item, false)
}

func (s *Store) ApplyMigrationWritePolicy(ctx context.Context, state spi.MigrationCutoverState, policy domain.WritePolicy, expected string) (string, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return "", domain.Internal("begin migration write policy", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var current domain.WritePolicy
	if err := tx.QueryRow(ctx, "SELECT write_policy FROM repositories WHERE id=$1 FOR UPDATE", state.Job.TargetRepoID).Scan(&current); err != nil {
		return "", domain.Internal("read target write policy", err)
	}
	evidence, err := migrationTargetEvidence(ctx, tx, state.Job.TargetRepoID, true)
	if err != nil {
		return "", err
	}
	item := spi.MigrationItem{Kind: spi.MigrationRepository, Key: "write_policy", Status: spi.MigrationSucceeded}
	switch {
	case evidence != expected:
		item.Status, item.Reason = spi.MigrationBlocked, "target changed before applying the Nexus write policy"
	case !policy.Valid():
		item.Status, item.Reason = spi.MigrationBlocked, "Nexus did not provide a supported write policy"
	case current == policy:
	case current == domain.WriteAllow || current == domain.WriteOnce && policy == domain.WriteDeny:
		if _, err := tx.Exec(ctx, "UPDATE repositories SET write_policy=$2,updated_at=now() WHERE id=$1",
			state.Job.TargetRepoID, policy); err != nil {
			return "", domain.Internal("apply migration write policy", err)
		}
		evidence, err = migrationTargetEvidence(ctx, tx, state.Job.TargetRepoID, true)
		if err != nil {
			return "", err
		}
	default:
		item.Status, item.Reason = spi.MigrationBlocked, "Nexus write policy would loosen the target write policy"
	}
	if err := recordMigrationItem(ctx, tx, state, item, false); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", domain.Internal("commit migration write policy", err)
	}
	return evidence, nil
}
