package postgres

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
)

func (s *Store) MigrationTargetEvidence(ctx context.Context, repo domain.RepoID, includeAssets bool) (string, error) {
	return migrationTargetEvidence(ctx, s.pool, repo, includeAssets)
}

func migrationTargetEvidence(ctx context.Context, db rowQuerier, repo domain.RepoID, includeAssets bool) (string, error) {
	var evidence string
	err := db.QueryRow(ctx, `SELECT md5(jsonb_build_array(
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
		)::text) FROM repositories r LEFT JOIN routing_rules rr ON rr.id=r.routing_rule_id WHERE r.id=$1`, repo, includeAssets).Scan(&evidence)
	if err != nil {
		return "", domain.Internal("read migration target evidence", err)
	}
	return evidence, nil
}
