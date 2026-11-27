package domain

import "slices"

const MaxGroupDepth = 8
const MaxGroupEdges = 1024

// WalkGroup follows configured edges in order. Each occurrence in a diamond
// consumes budget and carries the independent authorization chain for that path.
func WalkGroup(root Repository, load func(RepoID) (Repository, error), visible func(Repository) (bool, error), leaf func(Repository)) error {
	edges := 0
	var walk func(Repository, []Repository) error
	walk = func(group Repository, ancestors []Repository) error {
		if len(ancestors) >= MaxGroupDepth {
			return InvalidInput("group depth exceeds eight at " + group.Name)
		}
		for _, a := range ancestors {
			if a.ID == group.ID {
				return InvalidInput("group membership cycle at " + group.Name)
			}
		}
		chain := append(slices.Clip(ancestors), group)
		if len(group.MemberIDs) > MaxGroupEdges-edges {
			return InvalidInput("group edge budget exceeded at " + group.Name)
		}
		seen := make(map[RepoID]bool, len(group.MemberIDs))
		for _, id := range group.MemberIDs {
			edges++
			if edges > MaxGroupEdges {
				return InvalidInput("group edge budget exceeded at " + group.Name)
			}
			if seen[id] {
				return InvalidInput("duplicate member of " + group.Name)
			}
			seen[id] = true
			member, err := load(id)
			if err != nil {
				return err
			}
			if member.Format != root.Format {
				return InvalidInput("group member format mismatch at " + member.Name)
			}
			if visible != nil {
				ok, err := visible(member)
				if err != nil {
					return err
				}
				if !ok {
					continue
				}
			}
			if member.Type == RepoTypeGroup {
				if err := walk(member, chain); err != nil {
					return err
				}
			} else if leaf != nil {
				member.GroupAncestors = chain
				leaf(member)
			}
		}
		return nil
	}
	return walk(root, nil)
}
