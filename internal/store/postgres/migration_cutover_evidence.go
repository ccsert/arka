package postgres

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
)

const invalidCutoverAdminEvidence = "invalid-existing-administrator"

func (s *Store) MigrationTargetEvidence(ctx context.Context, repo domain.RepoID, includeAssets bool) (string, error) {
	evidence, err := migrationTargetEvidence(ctx, s.pool, repo, includeAssets)
	if err == nil && evidence == invalidCutoverAdminEvidence {
		return "", domain.Conflict("preexisting target administrator changed during migration")
	}
	return evidence, err
}

func migrationTargetEvidence(ctx context.Context, db rowQuerier, repo domain.RepoID, includeAssets bool) (string, error) {
	var evidence string
	err := db.QueryRow(ctx, `SELECT CASE WHEN confirmed.valid IS FALSE THEN $5 ELSE md5(jsonb_build_array(
		r.repo_type,r.format,r.online,r.anonymous_read,r.write_policy,r.upstream_config,r.proxy_policy,r.format_config,
		r.routing_rule_id,rr.mode,rr.matchers,EXISTS(SELECT 1 FROM migration_cutover_routing WHERE rule_id=r.routing_rule_id),
		CASE WHEN $2 THEN jsonb_build_array(r.asset_count,r.used_bytes,
			(SELECT generation FROM policy_generations WHERE scope_key='cutover_assets:'||r.id::text)) END,
		(SELECT jsonb_agg(gm.member_id ORDER BY gm.position) FROM group_members gm WHERE gm.group_id=r.id),
		(SELECT jsonb_agg(jsonb_build_array(g.id,g.user_id,g.team_id,g.permission,g.path_prefix,cs.expression,
			t.role,t.capabilities,t.external_groups,u.role,u.disabled,
			(SELECT jsonb_agg(jsonb_build_array(m.user_id,m.source,mu.role,mu.disabled) ORDER BY m.user_id)
			 FROM team_members m JOIN users mu ON mu.id=m.user_id WHERE m.team_id=g.team_id))
		 ORDER BY g.id)
		 FROM repository_grants g LEFT JOIN content_selectors cs ON cs.id=g.selector_id
		 LEFT JOIN teams t ON t.id=g.team_id LEFT JOIN users u ON u.id=g.user_id WHERE g.repo_id=r.id)
		)::text || COALESCE(confirmed.evidence, '')) END
		FROM repositories r LEFT JOIN routing_rules rr ON rr.id=r.routing_rule_id
		LEFT JOIN LATERAL (
			SELECT jsonb_agg(jsonb_build_array(m.item_key,u.id) ORDER BY m.item_key)::text AS evidence,
				bool_and(COALESCE(u.role='admin' AND NOT u.disabled
					AND btrim(u.password_hash) <> '' AND u.password_hash <> $4, FALSE)) AS valid
			FROM migration_cutovers c JOIN migration_reconciliation m ON m.job_id=c.job_id
			LEFT JOIN users u ON u.username=m.item_key WHERE c.target_repo_id=r.id
			AND m.kind='user' AND m.status='succeeded' AND m.reason=$3
		) confirmed ON TRUE WHERE r.id=$1`,
		repo, includeAssets, existingCutoverAdmin, unloadedNexusPassword, invalidCutoverAdminEvidence).Scan(&evidence)
	if err != nil {
		return "", domain.Internal("read migration target evidence", err)
	}
	return evidence, nil
}
