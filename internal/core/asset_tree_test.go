package core

import (
	"context"
	"slices"
	"testing"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func TestAssetTreeParameters(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"///", ""}, {"/com/acme", "com/acme/"}, {"com/acme/", "com/acme/"}, {"foo%_ bar", "foo%_ bar/"},
	} {
		prefix, limit, err := assetTreeParameters(tc.raw, 0, "d:next")
		if err != nil || prefix != tc.want || limit != 200 {
			t.Errorf("prefix %q: got %q, %d, %v", tc.raw, prefix, limit, err)
		}
	}
	for _, prefix := range []string{"../foo", "foo/../bar", `foo\bar`, "foo/%2E%2E/bar", "foo/%5cbar"} {
		if _, _, err := assetTreeParameters(prefix, 2, ""); !domain.IsCode(err, domain.ErrCodeInvalidInput) {
			t.Errorf("prefix %q should be rejected, got %v", prefix, err)
		}
	}
	for _, cursor := range []string{"not-a-cursor", "d:", "x:file", "f:dir/file", "f:.."} {
		if _, _, err := assetTreeParameters("", 2, cursor); !domain.IsCode(err, domain.ErrCodeInvalidInput) {
			t.Errorf("cursor %q should be rejected, got %v", cursor, err)
		}
	}
	if _, _, err := assetTreeParameters("", 2, "f:%2E%2E"); err != nil {
		t.Errorf("cursor with literal percent escapes: %v", err)
	}
	if _, _, err := assetTreeParameters("", 501, ""); !domain.IsCode(err, domain.ErrCodeInvalidInput) {
		t.Errorf("out-of-range limit: %v", err)
	}
}

type treeTestStore struct {
	spi.Store
	repo  domain.Repository
	grant *domain.Grant
	query func(string, int, string, func(string) bool)
}

func (s treeTestStore) GetRepository(context.Context, domain.RepoID) (domain.Repository, error) {
	return s.repo, nil
}

func (s treeTestStore) GetUserRepoGrant(context.Context, domain.UserID, domain.RepoID) (domain.Grant, bool, error) {
	if s.grant == nil {
		return domain.Grant{}, false, nil
	}
	return *s.grant, true, nil
}

func (s treeTestStore) BrowseRepositoryTree(_ context.Context, _ domain.RepoID, prefix string, limit int, cursor string, allowed func(string) bool) (spi.AssetTreePage, error) {
	s.query(prefix, limit, cursor, allowed)
	return spi.AssetTreePage{HasMore: true, NextCursor: "f:a", TotalEntries: 3}, nil
}

func TestBrowseRepositoryTreeAppliesExactAssetScope(t *testing.T) {
	store := &treeTestStore{repo: domain.Repository{ID: domain.NewRepoID(), Online: true}}
	k := &Kernel{store: store, auth: auth.NewService(store, "", 0)}
	actor := domain.Principal{Authenticated: true, Role: domain.RoleMember, UserID: domain.NewUserID()}
	if _, err := k.BrowseRepositoryTree(t.Context(), actor, store.repo.ID, "", 2, ""); !domain.IsCode(err, domain.ErrCodeForbidden) {
		t.Fatalf("missing grant: %v", err)
	}
	store.grant = &domain.Grant{Permission: domain.PermRead, PathPrefix: "com/acme"}
	store.query = func(prefix string, limit int, cursor string, allowed func(string) bool) {
		if prefix != "com/" || limit != 2 || cursor != "d:acme" || allowed == nil {
			t.Fatalf("query = %q, %d, %q, scoped=%t", prefix, limit, cursor, allowed != nil)
		}
		var visible []string
		for _, path := range []string{"com/acme/file", "com/acme-other/file", "com/another/file"} {
			if allowed(path) {
				visible = append(visible, path)
			}
		}
		if !slices.Equal(visible, []string{"com/acme/file"}) {
			t.Fatalf("visible paths: %v", visible)
		}
	}
	tree, err := k.BrowseRepositoryTree(t.Context(), actor, store.repo.ID, "/com", 2, "d:acme")
	if err != nil || tree.Prefix != "com/" || !tree.Page.HasMore || tree.Page.NextCursor != "f:a" || tree.Page.TotalEntries != 3 {
		t.Fatalf("tree = %+v, %v", tree, err)
	}
}
