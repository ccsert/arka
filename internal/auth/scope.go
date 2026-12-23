package auth

import (
	"context"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/security/csel"
	"github.com/ccsert/arka/internal/spi"
)

type ResourceScope struct {
	Path, Namespace, Name string
	RepoDiscoveryOnly     bool
	DeferWriteToPutAsset  bool
}

func WithResourceScope(ctx context.Context, scope ResourceScope) context.Context {
	return context.WithValue(ctx, resourceScopeKey, scope)
}

func ResourceScopeFrom(ctx context.Context) ResourceScope {
	scope, _ := ctx.Value(resourceScopeKey).(ResourceScope)
	return scope
}

func HasResourceScope(ctx context.Context) bool {
	_, ok := ctx.Value(resourceScopeKey).(ResourceScope)
	return ok
}

// ValidResourcePath rejects invalid UTF-8, traversal and unsafe path characters.
func ValidResourcePath(path string) bool {
	if !utf8.ValidString(path) {
		return false
	}
	if !safePathSegments(path) {
		return false
	}
	// Proxy requests can interpret percent escapes again when building the upstream URL.
	if decoded, err := url.PathUnescape(path); err == nil && decoded != path {
		return safePathSegments(decoded)
	}
	return true
}

func safePathSegments(path string) bool {
	if strings.ContainsRune(path, '\\') || strings.IndexFunc(path, unicode.IsControl) >= 0 {
		return false
	}
	for segment := range strings.SplitSeq(path, "/") {
		if segment == ".." || segment == "." {
			return false
		}
	}
	return true
}

func NormalizePathPrefix(raw string) (string, error) {
	if !ValidResourcePath(raw) {
		return "", domain.InvalidInput("invalid path prefix")
	}
	prefix := strings.TrimLeft(strings.TrimSpace(raw), "/")
	if utf8.RuneCountInString(prefix) > 256 || !ValidResourcePath(prefix) ||
		prefix == "*" || strings.Contains(strings.TrimSuffix(prefix, "*"), "*") {
		return "", domain.InvalidInput("path prefix must have at most 256 characters and only one trailing wildcard")
	}
	return prefix, nil
}

func ScopeMatches(prefix string, scope ResourceScope) bool {
	if prefix == "" {
		return true
	}
	if !ValidResourcePath(scope.Path) {
		return false
	}
	if scope.RepoDiscoveryOnly || scope.DeferWriteToPutAsset {
		return true
	}
	candidates := []string{scope.Path, scope.Namespace, scope.Name}
	if scope.Namespace != "" && scope.Name != "" {
		candidates = append(candidates, scope.Namespace+"/"+scope.Name, scope.Namespace+"."+scope.Name)
	}
	dotStyle := strings.Contains(prefix, ".") && !strings.Contains(prefix, "/")
	for _, candidate := range candidates {
		candidate = strings.TrimLeft(candidate, "/")
		if candidate == "" || !ValidResourcePath(candidate) {
			continue
		}
		if matchesPrefix(prefix, candidate) {
			return true
		}
		if dotStyle && matchesPrefix(strings.ReplaceAll(prefix, ".", "/"), strings.ReplaceAll(candidate, ".", "/")) {
			return true
		}
	}
	return false
}

func matchesPrefix(prefix, candidate string) bool {
	if base, wildcard := strings.CutSuffix(prefix, "*"); wildcard {
		return strings.HasPrefix(candidate, base)
	}
	if strings.HasSuffix(prefix, "/") {
		return strings.HasPrefix(candidate, prefix)
	}
	return candidate == prefix || strings.HasPrefix(candidate, prefix+"/")
}

func (s *Service) AuthorizeRepository(ctx context.Context, p domain.Principal, repo domain.Repository, perm domain.Permission) error {
	check, err := s.RepositoryAccess(ctx, p, repo, perm)
	if err != nil {
		return err
	}
	if !check(ResourceScopeFrom(ctx)) {
		return domain.Forbidden("insufficient repository permission")
	}
	return nil
}

func (s *Service) AuthorizeRepositoryScope(ctx context.Context, p domain.Principal, repo domain.Repository, perm domain.Permission, scope ResourceScope) error {
	return s.AuthorizeRepository(WithResourceScope(ctx, scope), p, repo, perm)
}

// UsesGrantStore lets a search query enforce whole-repository grants in SQL
// only when it will consult the same authority as RepositoryAccess.
func (s *Service) UsesGrantStore(store spi.RBACGrantStore) bool {
	return s != nil && s.store != nil && s.grants != nil &&
		reflect.ValueOf(s.grants).Comparable() && s.grants == store
}

// RepositoryAccess loads grants once for callers that must filter multiple resources.
func (s *Service) RepositoryAccess(ctx context.Context, p domain.Principal, repo domain.Repository, perm domain.Permission) (func(ResourceScope) bool, error) {
	if !APITokenAllows(p, perm) {
		return nil, domain.Forbidden("API token scope does not permit the repository operation")
	}
	if len(repo.GroupAncestors) == 0 {
		return s.repositoryAccess(ctx, p, repo, perm)
	}
	// Discovery and every concrete asset must satisfy all grants along the
	// selected path, including reads initiated by proxy or metadata helpers.
	checks := make([]func(ResourceScope) bool, 0, len(repo.GroupAncestors)+1)
	for _, ancestor := range repo.GroupAncestors {
		check, err := s.repositoryAccess(ctx, p, ancestor, perm)
		if err != nil {
			return nil, err
		}
		checks = append(checks, check)
	}
	leaf, err := s.repositoryAccess(ctx, p, repo, perm)
	if err != nil {
		return nil, err
	}
	return func(scope ResourceScope) bool {
		for _, check := range checks {
			if !check(scope) {
				return false
			}
		}
		return leaf(scope)
	}, nil
}
func (s *Service) repositoryAccess(ctx context.Context, p domain.Principal, repo domain.Repository, perm domain.Permission) (func(ResourceScope) bool, error) {
	if !p.PublishRepoID.IsZero() && (p.PublishRepoID != repo.ID || perm == domain.PermAdmin || p.Role == domain.RoleAdmin) {
		return nil, domain.Forbidden("publication token is restricted to its repository")
	}
	if !repo.Online {
		return nil, domain.InvalidState(fmt.Sprintf("repository %q is offline", repo.Name))
	}
	if p.Authenticated && p.Role == domain.RoleAdmin || perm == domain.PermRead && repo.AnonymousRead {
		return func(ResourceScope) bool { return true }, nil
	}
	if !p.Authenticated {
		return nil, domain.Unauthorized("authentication required")
	}
	if s == nil || s.store == nil || p.UserID.IsZero() {
		return nil, domain.Forbidden("insufficient repository permission")
	}
	var grants []domain.Grant
	if s.grants != nil {
		var err error
		grants, err = s.grants.ListEffectiveUserRepoGrants(ctx, p.UserID, repo.ID)
		if err != nil {
			return nil, err
		}
	} else {
		grant, ok, err := s.store.GetUserRepoGrant(ctx, p.UserID, repo.ID)
		if err != nil {
			return nil, err
		}
		if ok {
			grants = append(grants, grant)
		}
	}
	match, err := compileGrantMatcher(grants, repo.Format, perm)
	if err != nil {
		return nil, err
	}
	return func(scope ResourceScope) bool {
		for _, grant := range grants {
			if match(grant, scope) {
				return true
			}
		}
		return false
	}, nil
}

// MatchingReadGrants returns every contributing grant, including stronger
// permissions. Discovery can identify scoped grants but cannot authorize a file.
func MatchingReadGrants(grants []domain.Grant, format string, scope ResourceScope) ([]domain.Grant, error) {
	match, err := compileGrantMatcher(grants, format, domain.PermRead)
	if err != nil {
		return nil, err
	}
	var matches []domain.Grant
	for _, g := range grants {
		if match(g, scope) {
			matches = append(matches, g)
		}
	}
	return matches, nil
}

func compileGrantMatcher(grants []domain.Grant, format string, perm domain.Permission) (func(domain.Grant, ResourceScope) bool, error) {
	selectors := make(map[domain.SelectorID]csel.Predicate)
	for _, g := range grants {
		if g.SelectorID == nil || selectors[*g.SelectorID] != nil {
			continue
		}
		test, err := csel.Compile(g.SelectorExpression)
		if err != nil {
			return nil, domain.InvalidState("invalid stored content selector")
		}
		selectors[*g.SelectorID] = test
	}
	return func(grant domain.Grant, scope ResourceScope) bool {
		scope.RepoDiscoveryOnly = scope.RepoDiscoveryOnly && perm == domain.PermRead
		scope.DeferWriteToPutAsset = scope.DeferWriteToPutAsset && perm == domain.PermWrite
		if grant.SelectorID != nil {
			if perm == domain.PermAdmin {
				return false
			}
			if !scope.RepoDiscoveryOnly && !scope.DeferWriteToPutAsset && (scope.Path == "" || !ValidResourcePath(scope.Path) || !selectors[*grant.SelectorID](format, scope.Path)) {
				return false
			}
		}
		return permissionSatisfies(grant.Permission, perm) && (perm != domain.PermAdmin || grant.PathPrefix == "") &&
			ScopeMatches(grant.PathPrefix, scope)
	}, nil
}
