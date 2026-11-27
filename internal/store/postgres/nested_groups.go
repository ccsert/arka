package postgres

import (
	"bytes"
	"context"
	"github.com/ccsert/arka/internal/domain"
	"github.com/jackc/pgx/v5"
	"slices"
)

// Serialize only topology writers. Under READ COMMITTED the query following
// the advisory lock sees the previous writer's committed graph.
func lockGroupTopology(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('arka:group-topology',0))")
	return err
}
func validateGroupTopology(ctx context.Context, tx pgx.Tx, id domain.RepoID) error {
	rows, err := tx.Query(ctx, `WITH RECURSIVE ancestors(id) AS (
		SELECT $1::uuid UNION SELECT gm.group_id FROM group_members gm JOIN ancestors a ON gm.member_id=a.id
	), nodes(id) AS (
		SELECT id FROM ancestors UNION SELECT gm.member_id FROM group_members gm JOIN nodes n ON gm.group_id=n.id
	) SELECT r.id,r.name,r.format,r.repo_type,gm.member_id,EXISTS(SELECT FROM ancestors a WHERE a.id=r.id)
	FROM nodes JOIN repositories r USING(id) LEFT JOIN group_members gm ON gm.group_id=r.id ORDER BY r.id,gm.position`, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	nodes := make(map[domain.RepoID]domain.Repository)
	var roots []domain.RepoID
	for rows.Next() {
		var r domain.Repository
		var member *domain.RepoID
		var ancestor bool
		if err := rows.Scan(&r.ID, &r.Name, &r.Format, &r.Type, &member, &ancestor); err != nil {
			return err
		}
		prior, ok := nodes[r.ID]
		if !ok && ancestor {
			roots = append(roots, r.ID)
		}
		if member != nil {
			r.MemberIDs = append(prior.MemberIDs, *member)
		}
		nodes[r.ID] = r
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range roots {
		if err := domain.WalkGroup(nodes[id], func(id domain.RepoID) (domain.Repository, error) { return nodes[id], nil }, nil, nil); err != nil {
			return err
		}
	}
	// The repository trigger advances the edited node. A descendant change
	// also invalidates every enclosing group's scoped generation.
	slices.SortFunc(roots, func(a, b domain.RepoID) int { return bytes.Compare(a.UUID[:], b.UUID[:]) })
	for _, ancestor := range roots {
		if ancestor != id {
			if _, err := tx.Exec(ctx, "SELECT arka_bump_generation($1)", "repo:"+ancestor.String()); err != nil {
				return err
			}
		}
	}
	return nil
}
