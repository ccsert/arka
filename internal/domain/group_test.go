package domain

import "testing"

func TestWalkGroupPreservesVisibleDiamondPath(t *testing.T) {
	node := func(kind RepoType, members ...RepoID) Repository {
		return Repository{ID: NewRepoID(), Format: "test", Type: kind, MemberIDs: members}
	}
	leaf := node(RepoTypeHosted)
	a, b := node(RepoTypeGroup, leaf.ID), node(RepoTypeGroup, leaf.ID)
	root := node(RepoTypeGroup, a.ID, b.ID)
	nodes := map[RepoID]Repository{leaf.ID: leaf, a.ID: a, b.ID: b}
	load := func(id RepoID) (Repository, error) { return nodes[id], nil }
	var paths []RepoID
	collect := func(r Repository) { paths = append(paths, r.GroupAncestors[1].ID) }
	if err := WalkGroup(root, load, nil, collect); err != nil || len(paths) != 2 || paths[0] != a.ID || paths[1] != b.ID {
		t.Fatal(paths, err)
	}
	paths = nil
	if err := WalkGroup(root, load, func(r Repository) (bool, error) { return r.ID != a.ID, nil }, collect); err != nil || len(paths) != 1 || paths[0] != b.ID {
		t.Fatal(paths, err)
	}
	root.MemberIDs = nil
	for range MaxGroupEdges + 1 {
		r := node(RepoTypeHosted)
		nodes[r.ID] = r
		root.MemberIDs = append(root.MemberIDs, r.ID)
	}
	if err := WalkGroup(root, load, nil, nil); err == nil {
		t.Fatal("accepted excess edge budget")
	}
}
