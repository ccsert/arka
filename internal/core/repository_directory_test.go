package core

import (
	"context"
	"slices"
	"testing"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type repositoryDirectoryTestStore struct {
	spi.Store
	repos    []domain.Repository
	grants   map[domain.RepoID]domain.Grant
	statsFor []domain.RepoID
}

func (s *repositoryDirectoryTestStore) ListRepositories(context.Context, string, string) ([]domain.Repository, error) {
	return s.repos, nil
}

func (s *repositoryDirectoryTestStore) GetUserRepoGrant(_ context.Context, _ domain.UserID, repo domain.RepoID) (domain.Grant, bool, error) {
	grant, ok := s.grants[repo]
	return grant, ok, nil
}

func (s *repositoryDirectoryTestStore) RepositoryStatsBatch(_ context.Context, ids []domain.RepoID) (map[domain.RepoID]spi.OverviewStats, error) {
	s.statsFor = slices.Clone(ids)
	return nil, nil
}

func TestRepositoryDirectoryStatsOnlyForReadablePage(t *testing.T) {
	full := domain.Repository{ID: domain.NewRepoID(), Name: "alpha", Online: true}
	scoped := domain.Repository{ID: domain.NewRepoID(), Name: "beta", Online: true}
	denied := domain.Repository{ID: domain.NewRepoID(), Name: "gamma", Online: true}
	store := &repositoryDirectoryTestStore{
		repos: []domain.Repository{full, scoped, denied},
		grants: map[domain.RepoID]domain.Grant{
			full.ID:   {Permission: domain.PermWrite},
			scoped.ID: {Permission: domain.PermRead, PathPrefix: "public/"},
		},
	}
	k := &Kernel{store: store, auth: auth.NewService(store, "", 0)}
	admin := domain.Principal{Authenticated: true, Role: domain.RoleAdmin}
	member := domain.Principal{Authenticated: true, Role: domain.RoleMember, UserID: domain.NewUserID()}
	for _, tc := range []struct {
		actor        domain.Principal
		query        RepositoryDirectoryQuery
		total        int
		repos, usage []domain.RepoID
	}{
		{admin, RepositoryDirectoryQuery{Limit: 1, Offset: 1}, 3, []domain.RepoID{scoped.ID}, []domain.RepoID{scoped.ID}},
		{admin, RepositoryDirectoryQuery{}, 3, []domain.RepoID{full.ID, scoped.ID, denied.ID}, []domain.RepoID{full.ID, scoped.ID, denied.ID}},
		{member, RepositoryDirectoryQuery{Limit: 1}, 2, []domain.RepoID{full.ID}, []domain.RepoID{full.ID}},
		{member, RepositoryDirectoryQuery{Limit: 1, Offset: 1}, 2, []domain.RepoID{scoped.ID}, nil},
		{member, RepositoryDirectoryQuery{Limit: 1, Offset: 2}, 2, nil, nil},
		{member, RepositoryDirectoryQuery{Query: " BETA "}, 1, []domain.RepoID{scoped.ID}, nil},
		{member, RepositoryDirectoryQuery{SkipStats: true}, 2, []domain.RepoID{full.ID, scoped.ID}, nil},
		{domain.AnonymousPrincipal(), RepositoryDirectoryQuery{Limit: 1}, 0, nil, nil},
	} {
		store.statsFor = nil
		page, err := k.ListRepositoryDirectory(t.Context(), tc.actor, tc.query)
		if err != nil || page.Total != tc.total || !slices.Equal(repositoryIDs(page.Repositories), tc.repos) || !slices.Equal(store.statsFor, tc.usage) {
			t.Fatalf("query=%+v page=%+v usage=%v err=%v", tc.query, page, store.statsFor, err)
		}
	}
}

func (s *repositoryDirectoryTestStore) GetRepository(_ context.Context, id domain.RepoID) (domain.Repository, error) {
	for _, repo := range s.repos {
		if repo.ID == id {
			return repo, nil
		}
	}
	return domain.Repository{}, domain.NotFound("repository not found")
}

func TestRepositoryDirectoryFiltersGroupMembers(t *testing.T) {
	group := domain.Repository{ID: domain.NewRepoID(), Name: "group", Type: domain.RepoTypeGroup, Online: true, AnonymousRead: true}
	private := domain.Repository{ID: domain.NewRepoID(), Name: "private", Online: true}
	public := domain.Repository{ID: domain.NewRepoID(), Name: "public", Online: true, AnonymousRead: true}
	scoped := domain.Repository{ID: domain.NewRepoID(), Name: "scoped", Online: true}
	group.MemberIDs = []domain.RepoID{private.ID, public.ID, scoped.ID}
	store := &repositoryDirectoryTestStore{
		repos: []domain.Repository{group, private, public, scoped},
		grants: map[domain.RepoID]domain.Grant{
			scoped.ID: {Permission: domain.PermRead, PathPrefix: "allowed/"},
		},
	}
	k := &Kernel{store: store, auth: auth.NewService(store, "", 0)}
	admin := domain.Principal{Authenticated: true, Role: domain.RoleAdmin}
	member := domain.Principal{Authenticated: true, Role: domain.RoleMember, UserID: domain.NewUserID()}
	assertMembers := func(actor domain.Principal, want ...domain.RepoID) {
		t.Helper()
		page, err := k.ListRepositoryDirectory(t.Context(), actor, RepositoryDirectoryQuery{Query: "group", Limit: 1})
		if err != nil || len(page.Repositories) != 1 || !slices.Equal(page.Repositories[0].MemberIDs, want) {
			t.Fatalf("page=%+v err=%v, want %v", page, err, want)
		}
	}
	assertMembers(domain.AnonymousPrincipal(), public.ID)
	assertMembers(member, public.ID, scoped.ID)
	assertMembers(admin, group.MemberIDs...)
	store.grants[group.ID] = domain.Grant{Permission: domain.PermAdmin}
	assertMembers(member, group.MemberIDs...)
}
