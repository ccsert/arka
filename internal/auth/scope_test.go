package auth

import (
	"context"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func TestResourceScopeMatching(t *testing.T) {
	for _, tc := range []struct {
		prefix string
		scope  ResourceScope
		want   bool
	}{
		{"", ResourceScope{}, true},
		{"team-a/", ResourceScope{Path: "/team-a/file.txt"}, true},
		{"team-a/", ResourceScope{Path: "team-ab/file.txt"}, false},
		{"releases", ResourceScope{Path: "releases/v1"}, true},
		{"releases", ResourceScope{Path: "releases-old/v1"}, false},
		{"@corp/*", ResourceScope{Namespace: "@corp", Name: "pkg"}, true},
		{"@corp/pkg", ResourceScope{Path: "@corp/pkg/-/archive"}, true},
		{"com.company.*", ResourceScope{Namespace: "com.company", Name: "app"}, true},
		{"com.company.*", ResourceScope{Path: "com/company/app/maven-metadata.xml"}, true},
		{"com.company.*", ResourceScope{Path: "com/company-other/app/file"}, false},
		{"team-a/", ResourceScope{Name: "team-a/image"}, true},
		{"gems/corp-*", ResourceScope{Path: "gems/corp-widget.gem"}, true},
		{"gems/corp-*", ResourceScope{Path: "gems/other.gem", DeferWriteToPutAsset: true}, true},
		{"team-a/", ResourceScope{Path: "team-a/../secret", RepoDiscoveryOnly: true}, false},
		{"team-a/", ResourceScope{Path: "team-a/\\secret"}, false},
	} {
		if got := ScopeMatches(tc.prefix, tc.scope); got != tc.want {
			t.Errorf("ScopeMatches(%q, %+v) = %t, want %t", tc.prefix, tc.scope, got, tc.want)
		}
	}
	if got, err := NormalizePathPrefix("  /team-a/  "); err != nil || got != "team-a/" {
		t.Fatalf("normalized = %q, err=%v", got, err)
	}
	for _, prefix := range []string{"../outside", "a/..", "a\\b", "a\x00b", "a\nb", "a*b", strings.Repeat("x", 257)} {
		if _, err := NormalizePathPrefix(prefix); err == nil {
			t.Errorf("accepted invalid prefix %q", prefix)
		}
	}
}

type scopedGrantStore struct {
	spi.IdentityStore
	grants []domain.Grant
}

func (s scopedGrantStore) ListEffectiveUserRepoGrants(context.Context, domain.UserID, domain.RepoID) ([]domain.Grant, error) {
	return s.grants, nil
}

func TestScopedAdminAndPreliminaryChecks(t *testing.T) {
	ctx := context.Background()
	store := &scopedGrantStore{grants: []domain.Grant{{PathPrefix: "team-a/", Permission: domain.PermAdmin}}}
	svc := NewService(store, "key", 0)
	p := domain.Principal{UserID: domain.NewUserID(), Authenticated: true, Role: domain.RoleMember}
	repo := domain.Repository{ID: domain.NewRepoID(), Online: true}
	for _, tc := range []struct {
		perm    domain.Permission
		scope   ResourceScope
		allowed bool
	}{
		{domain.PermAdmin, ResourceScope{Path: "team-a/item"}, false},
		{domain.PermWrite, ResourceScope{RepoDiscoveryOnly: true}, false},
		{domain.PermRead, ResourceScope{DeferWriteToPutAsset: true}, false},
		{domain.PermRead, ResourceScope{RepoDiscoveryOnly: true}, true},
		{domain.PermWrite, ResourceScope{DeferWriteToPutAsset: true}, true},
		{domain.PermWrite, ResourceScope{Path: "team-a/item"}, true},
	} {
		got := svc.AuthorizeRepositoryScope(ctx, p, repo, tc.perm, tc.scope)
		if (got == nil) != tc.allowed {
			t.Fatalf("allow %q with %+v: %v", tc.perm, tc.scope, got)
		}
	}
	store.grants = append(store.grants, domain.Grant{Permission: domain.PermAdmin})
	if err := svc.AuthorizeRepositoryScope(ctx, p, repo, domain.PermAdmin, ResourceScope{}); err != nil {
		t.Fatal(err)
	}
}

func TestSelectorGrantsAreScopedAndAdditive(t *testing.T) {
	id := domain.NewSelectorID()
	store := &scopedGrantStore{grants: []domain.Grant{{Permission: domain.PermRead, SelectorID: &id, SelectorExpression: `format == "raw" && path =~ "/team/[a-z]+"`}, {Permission: domain.PermRead, PathPrefix: "docs/"}}}
	svc := NewService(store, "key", 0)
	p := domain.Principal{UserID: domain.NewUserID(), Authenticated: true}
	repo := domain.Repository{Online: true, Format: "raw"}
	check, err := svc.RepositoryAccess(t.Context(), p, repo, domain.PermRead)
	if err != nil {
		t.Fatal(err)
	}
	for path, ok := range map[string]bool{"": false, "team/binary": true, "team/other/file": false, "docs/guide": true, "file": false} {
		if check(ResourceScope{Path: path}) != ok {
			t.Fatal(path, ok)
		}
	}
	store.grants[0].SelectorExpression = "unknown()"
	if _, err := svc.RepositoryAccess(t.Context(), p, repo, domain.PermRead); err == nil {
		t.Fatal("invalid stored selector accepted")
	}
}
