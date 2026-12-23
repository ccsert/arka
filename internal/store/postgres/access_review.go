package postgres

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

var _ spi.AccessReviewStore = (*Store)(nil)

// Only flag provable coverage. Overlapping but nonidentical prefixes and
// unrelated selectors are deliberately excluded from redundancy findings.
const redundantGrants = `SELECT u.id AS user_id,NULL::uuid AS team_id,u.username AS subject,r.id AS repo_id,
 r.name AS repo,g.permission,g.path_prefix,g.id AS grant_id,g.selector_id,coalesce((SELECT expression FROM content_selectors WHERE id=g.selector_id),'') AS selector,coverage.reason,NULL::timestamptz AS activity
 FROM repository_grants g JOIN users u ON u.id=g.user_id JOIN repositories r ON r.id=g.repo_id
 CROSS JOIN LATERAL (SELECT CASE
 WHEN u.role='admin' OR EXISTS(SELECT FROM team_members m JOIN teams t ON t.id=m.team_id WHERE m.user_id=u.id AND t.role='admin') THEN 'admin'
 WHEN g.permission='read' AND r.anonymous_read THEN 'public'
 WHEN EXISTS(SELECT FROM repository_grants other JOIN team_members m ON m.team_id=other.team_id AND m.user_id=u.id
  WHERE other.repo_id=g.repo_id AND (other.path_prefix='' OR other.path_prefix=g.path_prefix)
  AND (other.selector_id IS NULL OR other.selector_id=g.selector_id)
  AND array_position(ARRAY['read','write','admin'],other.permission)>=array_position(ARRAY['read','write','admin'],g.permission)) THEN 'team'
 WHEN EXISTS(SELECT FROM repository_grants other WHERE other.user_id=u.id AND other.repo_id=g.repo_id
  AND other.id<>g.id AND other.path_prefix='' AND other.selector_id IS NULL
  AND array_position(ARRAY['read','write','admin'],other.permission)>=array_position(ARRAY['read','write','admin'],g.permission)) THEN 'direct'
 END AS reason) coverage
 WHERE NOT u.disabled AND coverage.reason IS NOT NULL`

const broadGrants = `SELECT u.id AS user_id,t.id AS team_id,coalesce(u.username,t.name) AS subject,r.id AS repo_id,
 r.name AS repo,g.permission,g.path_prefix,g.id AS grant_id,g.selector_id,'' AS selector,'broad' AS reason,NULL::timestamptz AS activity
 FROM repository_grants g JOIN repositories r ON r.id=g.repo_id
 LEFT JOIN users u ON u.id=g.user_id LEFT JOIN teams t ON t.id=g.team_id
 WHERE g.permission IN ('write','admin') AND g.path_prefix='' AND g.selector_id IS NULL AND NOT coalesce(u.disabled,false)`

// Missing historical evidence can result from audit retention. This is an
// advisory list and never disables an account or revokes credentials.
const idleAccounts = `WITH logins AS (
 SELECT resource_id,max(created_at) AS used FROM audit_events WHERE action IN ('auth.login','auth.oidc.login')
 AND outcome='success' AND resource_type='user' GROUP BY resource_id
), tokens AS (SELECT user_id,max(last_used_at) AS used FROM api_tokens GROUP BY user_id)
 SELECT u.id AS user_id,NULL::uuid AS team_id,u.username AS subject,NULL::uuid AS repo_id,
 '' AS repo,'' AS permission,'' AS path_prefix,NULL::uuid AS grant_id,NULL::uuid AS selector_id,'' AS selector,'idle' AS reason,greatest(l.used,t.used) AS activity
 FROM users u LEFT JOIN logins l ON l.resource_id=u.id::text LEFT JOIN tokens t ON t.user_id=u.id
 WHERE NOT u.disabled AND greatest(u.created_at,l.used,t.used)<now()-$3::int*interval '24 hours'`

func (s *Store) ReviewAccess(ctx context.Context, kind string, days, limit, offset int) ([]domain.AccessFinding, int, error) {
	args := []any{limit, offset}
	var query string
	switch kind {
	case "redundant":
		query = redundantGrants
	case "broad":
		query = broadGrants
	case "idle":
		query = idleAccounts
		args = append(args, days)
	default:
		return nil, 0, domain.InvalidInput("unknown review type")
	}
	rows, err := s.readQueries(ctx).Query(ctx, `WITH findings AS (`+query+`), page AS (
 SELECT * FROM findings ORDER BY subject,repo,path_prefix,permission,reason,user_id,team_id,grant_id LIMIT $1 OFFSET $2)
 SELECT p.grant_id,p.selector_id,p.user_id,p.team_id,p.subject,p.repo_id,p.repo,p.permission,p.path_prefix,p.selector,p.reason,p.activity,c.n
 FROM (SELECT count(*) n FROM findings) c LEFT JOIN page p ON true
 ORDER BY subject,repo,path_prefix,permission,reason,user_id,team_id,grant_id`, args...)
	if err != nil {
		return nil, 0, domain.Internal("review access", err)
	}
	defer rows.Close()
	var items []domain.AccessFinding
	var total int
	for rows.Next() {
		var f domain.AccessFinding
		var subject, repo, permission, prefix, selector, reason *string
		if err := rows.Scan(&f.GrantID, &f.SelectorID, &f.UserID, &f.TeamID, &subject, &f.RepoID, &repo, &permission, &prefix, &selector, &reason, &f.LastActivity, &total); err != nil {
			return nil, 0, domain.Internal("read access review", err)
		}
		if subject != nil {
			f.Selector = *selector
			f.Subject, f.RepoName, f.Permission, f.Prefix, f.Reason = *subject, *repo, domain.Permission(*permission), *prefix, *reason
			items = append(items, f)
		}
	}
	return items, total, rows.Err()
}
