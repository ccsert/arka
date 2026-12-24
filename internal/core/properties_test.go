package core

import (
	"context"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type groupPropertyStore struct {
	spi.Store
	spi.BuildStore
	repos  map[domain.RepoID]domain.Repository
	grants map[domain.RepoID]domain.Grant
	assets map[domain.AssetID]domain.Asset
	props  map[domain.AssetID][]domain.PropertyEntry
}

func (s *groupPropertyStore) GetRepository(_ context.Context, id domain.RepoID) (domain.Repository, error) {
	if r, ok := s.repos[id]; ok {
		return r, nil
	}
	return domain.Repository{}, domain.NotFound("repository not found")
}

func (s *groupPropertyStore) GetUserRepoGrant(_ context.Context, _ domain.UserID, repoID domain.RepoID) (domain.Grant, bool, error) {
	g, ok := s.grants[repoID]
	return g, ok, nil
}

func (s *groupPropertyStore) GetAssetByID(_ context.Context, id domain.AssetID) (domain.Asset, error) {
	if a, ok := s.assets[id]; ok {
		return a, nil
	}
	return domain.Asset{}, domain.NotFound("asset not found")
}

func (s *groupPropertyStore) ListAssetProperties(_ context.Context, id domain.AssetID) ([]domain.PropertyEntry, error) {
	return append([]domain.PropertyEntry(nil), s.props[id]...), nil
}

func (s *groupPropertyStore) SaveAssetProperties(_ context.Context, id domain.AssetID, entries []domain.PropertyEntry, _ bool) ([]domain.PropertyEntry, error) {
	s.props[id] = append([]domain.PropertyEntry(nil), entries...)
	return s.props[id], nil
}

func (s *groupPropertyStore) DeleteAssetProperty(context.Context, domain.AssetID, string) error {
	return nil
}

func (s *groupPropertyStore) WithBuildWrite(ctx context.Context, _ []domain.RepoID, _ domain.RepoID, fn func(context.Context) error) error {
	return fn(ctx)
}

func (s *groupPropertyStore) InsertAuditEvent(context.Context, domain.AuditEvent) error { return nil }

func TestGetAssetPropertiesResolvesGroupMemberAndDeniesGroupWrites(t *testing.T) {
	member := domain.Repository{ID: domain.NewRepoID(), Name: "hosted", Format: "test", Type: domain.RepoTypeHosted, Online: true}
	other := domain.Repository{ID: domain.NewRepoID(), Name: "outside", Format: "test", Type: domain.RepoTypeHosted, Online: true}
	group := domain.Repository{
		ID: domain.NewRepoID(), Name: "group", Format: "test", Type: domain.RepoTypeGroup, Online: true,
		MemberIDs: []domain.RepoID{member.ID},
	}
	visibleAsset := domain.Asset{ID: domain.NewAssetID(), RepoID: member.ID, Path: "visible/pkg.tgz"}
	hiddenAsset := domain.Asset{ID: domain.NewAssetID(), RepoID: member.ID, Path: "hidden/pkg.tgz"}
	outsideAsset := domain.Asset{ID: domain.NewAssetID(), RepoID: other.ID, Path: "visible/other.tgz"}

	store := &groupPropertyStore{
		repos: map[domain.RepoID]domain.Repository{group.ID: group, member.ID: member, other.ID: other},
		grants: map[domain.RepoID]domain.Grant{
			group.ID:  {Permission: domain.PermRead, PathPrefix: "visible/"},
			member.ID: {Permission: domain.PermRead, PathPrefix: "visible/"},
		},
		assets: map[domain.AssetID]domain.Asset{
			visibleAsset.ID: visibleAsset,
			hiddenAsset.ID:  hiddenAsset,
			outsideAsset.ID: outsideAsset,
		},
		props: map[domain.AssetID][]domain.PropertyEntry{
			visibleAsset.ID: {{Key: "env", Value: "prod"}},
			hiddenAsset.ID:  {{Key: "secret", Value: "yes"}},
			outsideAsset.ID: {{Key: "other", Value: "no"}},
		},
	}
	authSvc := auth.NewService(store, "group-properties-test-key", time.Hour)
	kernel := NewKernel(KernelOptions{Store: store, Auth: authSvc})
	reader := domain.Principal{UserID: domain.NewUserID(), Username: "reader", Role: domain.RoleMember, Authenticated: true}
	admin := domain.Principal{UserID: domain.NewUserID(), Username: "admin", Role: domain.RoleAdmin, Authenticated: true}

	entries, err := kernel.GetAssetProperties(t.Context(), reader, group.ID, visibleAsset.ID)
	if err != nil || len(entries) != 1 || entries[0].Key != "env" || entries[0].Value != "prod" {
		t.Fatalf("group readable asset properties: got %+v, err %v", entries, err)
	}
	if _, err := kernel.GetAssetProperties(t.Context(), reader, group.ID, hiddenAsset.ID); !domain.IsCode(err, domain.ErrCodeForbidden) {
		t.Fatalf("group hidden asset properties: err = %v, want forbidden", err)
	}
	if _, err := kernel.GetAssetProperties(t.Context(), admin, group.ID, outsideAsset.ID); !domain.IsCode(err, domain.ErrCodeNotFound) {
		t.Fatalf("outside asset properties via group: err = %v, want not found", err)
	}
	// Group endpoints must never permit property mutation.
	if _, err := kernel.SetAssetProperties(t.Context(), admin, group.ID, visibleAsset.ID, []domain.PropertyEntry{{Key: "k", Value: "v"}}, "merge"); !domain.IsCode(err, domain.ErrCodeNotFound) {
		t.Fatalf("SetAssetProperties via group: err = %v, want not found", err)
	}
}
