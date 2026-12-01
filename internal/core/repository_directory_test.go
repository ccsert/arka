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
