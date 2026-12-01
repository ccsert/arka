package postgres

import (
	"context"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

// ReadMetadataCatalogRevision reads the graph, its ordered edges, revocations
// and the next time-driven policy change in one primary snapshot. The shared
// invalidation channel carries hints; the primary read is authoritative.
func (s *Store) ReadMetadataCatalogRevision(ctx context.Context, root domain.RepoID) (string, time.Time, error) {
	const query = `
WITH RECURSIVE graph(id) AS (
    SELECT id FROM repositories WHERE id = $1
    UNION
    SELECT m.member_id FROM group_members m JOIN graph g ON g.id = m.group_id
), deadlines(expires) AS (
    SELECT a.expires_at FROM graph g JOIN quarantine_allowlists a ON a.repo_id = g.id
    UNION ALL
    SELECT (e->>'ExpiresAt')::timestamptz
    FROM graph g JOIN security_policies p ON p.repo_id = g.id
    CROSS JOIN LATERAL jsonb_array_elements(p.license_exemptions) e
), revision AS (
    SELECT jsonb_build_array(
        (SELECT jsonb_agg(jsonb_build_array(r.id, r.name, r.repo_type, r.format, r.online, r.anonymous_read,
            r.pool_id, r.upstream_config, r.format_config, r.proxy_policy, r.routing_rule_id, r.updated_at,
            a.generation, e.generation, cfg.generation) ORDER BY r.id)
         FROM graph g JOIN repositories r USING (id)
         LEFT JOIN policy_generations a ON a.scope_key = 'metadata:' || r.id::text
         LEFT JOIN policy_generations e ON e.scope_key = 'metadata-evidence:' || r.id::text
         LEFT JOIN policy_generations cfg ON cfg.scope_key = 'repo:' || r.id::text),
        (SELECT jsonb_agg(jsonb_build_array(m.group_id, m.position, m.member_id) ORDER BY m.group_id, m.position)
         FROM graph g JOIN group_members m ON m.group_id = g.id),
        (SELECT jsonb_agg(jsonb_build_array(scope_key,generation) ORDER BY scope_key)
         FROM policy_generations WHERE scope_key IN ('rbac','routing_rules','metadata-shared-evidence'))
    ) AS value, (SELECT min(expires) FROM deadlines WHERE expires > $2::timestamptz) AS deadline
)
SELECT encode(sha256(convert_to(jsonb_build_array(value, extract(epoch from deadline))::text, 'UTF8')), 'hex'), deadline
FROM revision WHERE EXISTS (SELECT 1 FROM graph)`
	var revision string
	var deadline *time.Time
	err := s.readQueries(ctx).QueryRow(ctx, query, root, time.Now()).Scan(&revision, &deadline)
	if deadline != nil {
		return revision, *deadline, securityRowError("read metadata catalog revision", err)
	}
	return revision, time.Time{}, securityRowError("read metadata catalog revision", err)
}

func (s *Store) ReadMetadataAssets(ctx context.Context, repo domain.RepoID, paths []string) (map[string]domain.Asset, error) {
	result := make(map[string]domain.Asset)
	if len(paths) == 0 {
		return result, nil
	}
	rows, err := s.readQueries(ctx).Query(ctx, "SELECT "+assetColumns+" FROM assets WHERE repo_id=$1 AND path=ANY($2)", repo, paths)
	if err != nil {
		return nil, securityRowError("read metadata assets", err)
	}
	defer rows.Close()
	for rows.Next() {
		a, err := scanAsset(rows)
		if err != nil {
			return nil, securityRowError("decode metadata assets", err)
		}
		result[a.Path] = a
	}
	return result, securityRowError("read metadata assets", rows.Err())
}
