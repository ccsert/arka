package core

import (
	"context"
	"testing"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type diamondStore struct {
	spi.Store
	nodes  map[domain.RepoID]domain.Repository
	grants map[domain.RepoID][]domain.Grant
}

func (s *diamondStore) GetRepository(_ context.Context, id domain.RepoID) (domain.Repository, error) {
	r, ok := s.nodes[id]
	if !ok {
		return r, domain.NotFound("missing member")
	}
	return r, nil
}
func (s *diamondStore) ListEffectiveUserRepoGrants(_ context.Context, _ domain.UserID, id domain.RepoID) ([]domain.Grant, error) {
	return s.grants[id], nil
}

type diamondGuard struct{ block domain.RepoID }

func (g diamondGuard) CheckDownload(_ context.Context, r domain.Repository, _ domain.Asset) error {
	if r.ID == g.block {
		return domain.Quarantined("blocked by parent policy")
	}
	return nil
}
func TestNestedDiamondSelectsFirstAuthorizedPath(t *testing.T) {
	s := &diamondStore{nodes: make(map[domain.RepoID]domain.Repository), grants: make(map[domain.RepoID][]domain.Grant)}
	makeRepo := func(kind domain.RepoType, ids ...domain.RepoID) domain.Repository {
		r := domain.Repository{ID: domain.NewRepoID(), Format: "fixture", Type: kind, Online: true, MemberIDs: ids}
		s.nodes[r.ID] = r
		s.grants[r.ID] = []domain.Grant{{Permission: domain.PermRead}}
		return r
	}
	leaf := makeRepo(domain.RepoTypeHosted)
	left, right := makeRepo(domain.RepoTypeGroup, leaf.ID), makeRepo(domain.RepoTypeGroup, leaf.ID)
	root := makeRepo(domain.RepoTypeGroup, left.ID, right.ID)
	s.grants[left.ID][0].PathPrefix = "a/"
	actor := domain.Principal{UserID: domain.NewUserID(), Authenticated: true, Role: domain.RoleMember}
	k := NewKernel(KernelOptions{Store: s, Auth: auth.NewService(s, "test", 0), DownloadGuard: diamondGuard{left.ID}})
	defer k.Shutdown(context.Background())
	for _, tc := range []struct {
		path    string
		parent  domain.Repository
		blocked bool
	}{{"a/file", left, true}, {"b/file", right, false}} {
		ctx := auth.WithResourceScope(t.Context(), auth.ResourceScope{Path: tc.path})
		members, err := k.ResolveGroupMembers(ctx, root, actor)
		if err != nil || len(members) != 1 {
			t.Fatal(members, err)
		}
		if chain := members[0].GroupAncestors; len(chain) != 2 || chain[1].ID != tc.parent.ID {
			t.Fatal(chain)
		}
		err = k.CheckDownload(ctx, members[0], domain.Asset{Path: tc.path})
		if domain.IsCode(err, domain.ErrCodeQuarantined) != tc.blocked {
			t.Fatal(tc.path, err)
		}
	}
}
