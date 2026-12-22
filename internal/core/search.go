package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type SearchAssetsQuery struct {
	spi.AssetSearchFilters
	Format, Repository   string
	Limit, Offset        int
	Cursor               string
	Bounded, PrimaryOnly bool
}

type SearchAssetResult = spi.AssetSearchMatch

func (k *Kernel) SearchAssets(ctx context.Context, actor domain.Principal, q SearchAssetsQuery) ([]SearchAssetResult, int64, error) {
	page, err := k.SearchAssetPage(ctx, actor, q)
	return page.Items, page.Total, err
}

func (k *Kernel) SearchAssetPage(ctx context.Context, actor domain.Principal, q SearchAssetsQuery) (spi.ScopedAssetSearchPage, error) {
	if q.Limit == 0 {
		q.Limit = 50
	}
	if q.Limit < 1 || q.Limit > 200 || q.Offset < 0 {
		return spi.ScopedAssetSearchPage{}, domain.InvalidInput("limit must be between 1 and 200 and offset must be non-negative")
	}
	q.SHA256, q.SHA1, q.MD5 = strings.ToLower(q.SHA256), strings.ToLower(q.SHA1), strings.ToLower(q.MD5)
	if q.PrimaryOnly && q.SHA256 == "" && q.SHA1 == "" && q.MD5 == "" && k.formats != nil {
		q.ExcludeEvidence = true
		q.PrimaryPathPrefixes = make(map[string]string)
		for _, desc := range k.formats.Descriptors() {
			f, _ := k.formats.Get(desc.Name)
			if primary, ok := f.(spi.SearchPrimaryAssets); ok {
				if prefix := primary.PrimaryAssetPathPrefix(); prefix != "" {
					q.PrimaryPathPrefixes[desc.Name] = prefix
				}
			}
		}
	}
	q.Bounded = q.Bounded || q.Cursor != ""
	if q.Bounded && q.VersionFirst {
		return spi.ScopedAssetSearchPage{}, domain.InvalidInput("version ordering requires offset pagination")
	}
	if q.Bounded && q.Offset != 0 {
		return spi.ScopedAssetSearchPage{}, domain.InvalidInput("cursor search cannot be combined with offset")
	}
	if catalog, ok := k.store.(spi.CatalogSearchStore); ok && !q.Bounded && !q.ExcludeEvidence && !q.VersionFirst && actor.PublishRepoID.IsZero() {
		grants, _ := k.store.(spi.RBACGrantStore)
		if auth.RequireAdmin(actor) == nil || !actor.Authenticated || k.auth.UsesGrantStore(grants) {
			page, err := catalog.SearchCatalogPage(ctx, actor, q.Format, q.Repository, q.AssetSearchFilters, q.Limit, q.Offset)
			if err != nil {
				return spi.ScopedAssetSearchPage{}, err
			}
			if !page.RequiresPathAuth {
				return spi.ScopedAssetSearchPage{Items: page.Items, Total: page.Total}, nil
			}
		}
	}
	var page spi.ScopedAssetSearchPage
	err := k.withReadSnapshot(ctx, func(ctx context.Context) error {
		var err error
		page, err = k.searchAssets(ctx, actor, q)
		return err
	})
	return page, err
}

type repositoryAccess struct {
	repo     domain.Repository
	check    func(auth.ResourceScope) bool
	unscoped bool
}

type catalogAccess struct {
	byID    map[domain.RepoID]repositoryAccess
	ids     []domain.RepoID
	scopes  []spi.AssetSearchScope
	allFull bool
}

func (a catalogAccess) allowed(k *Kernel, id domain.RepoID, path string) bool {
	entry, ok := a.byID[id]
	return ok && (entry.unscoped || entry.check(k.AssetScope(entry.repo, path, nil)))
}

func (k *Kernel) catalogAccess(ctx context.Context, actor domain.Principal, repos []domain.Repository, format string) (catalogAccess, error) {
	ctx, err := k.directoryContext(ctx, actor, repos)
	if err != nil {
		return catalogAccess{}, err
	}
	access := make(map[domain.RepoID]repositoryAccess, len(repos))
	ids := make([]domain.RepoID, 0, len(repos))
	scopes := make([]spi.AssetSearchScope, 0, len(repos))
	grants, _ := k.store.(spi.RBACGrantStore)
	allFull := true
	for _, repo := range repos {
		if !repo.Online || format != "" && format != repo.Format {
			continue
		}
		check, err := k.auth.RepositoryAccess(ctx, actor, repo, domain.PermRead)
		if domain.IsCode(err, domain.ErrCodeUnauthorized) || domain.IsCode(err, domain.ErrCodeForbidden) {
			continue
		}
		if err != nil {
			return catalogAccess{}, err
		}
		if check(auth.ResourceScope{RepoDiscoveryOnly: true}) {
			access[repo.ID] = repositoryAccess{repo, check, check(auth.ResourceScope{})}
			ids = append(ids, repo.ID)
			unscoped := access[repo.ID].unscoped
			allFull = allFull && unscoped
			scope := spi.AssetSearchScope{Repository: repo.ID}
			if !unscoped && k.auth.UsesGrantStore(grants) {
				effective, err := grants.ListEffectiveUserRepoGrants(ctx, actor.UserID, repo.ID)
				if err != nil {
					return catalogAccess{}, err
				}
				scope.Paths = k.searchPathRules(repo, effective)
			}
			scopes = append(scopes, scope)
		}
	}
	return catalogAccess{byID: access, ids: ids, scopes: scopes, allFull: allFull}, nil
}

func (k *Kernel) searchAssets(ctx context.Context, actor domain.Principal, q SearchAssetsQuery) (spi.ScopedAssetSearchPage, error) {
	repos, err := k.searchRepositories(ctx, q)
	if err != nil {
		return spi.ScopedAssetSearchPage{}, err
	}
	visibility, err := k.catalogAccess(ctx, actor, repos, q.Format)
	if err != nil {
		return spi.ScopedAssetSearchPage{}, err
	}
	access, ids, scopes, allFull := visibility.byID, visibility.ids, visibility.scopes, visibility.allFull
	presentations := make(map[domain.RepoID]spi.CatalogPresentation)
	if k.formats != nil {
		for id, entry := range access {
			driver, _ := k.formats.Get(entry.repo.Format)
			presentations[id] = spi.PresentationFor(driver)
		}
	}
	items := make([]SearchAssetResult, 0, q.Limit)
	var total int64
	allowed := func(id domain.RepoID, path string) bool {
		if !visibility.allowed(k, id, path) {
			return false
		}
		if q.ExcludeEvidence && presentations[id].Role(path, "").IsCompanion() {
			return false
		}
		prefix := q.PrimaryPathPrefixes[access[id].repo.Format]
		return prefix == "" || strings.HasPrefix(path, prefix)
	}
	withRepository := func(match spi.AssetSearchMatch) spi.AssetSearchMatch {
		repo := access[match.Asset.RepoID].repo
		match.Repository = spi.AssetSearchRepository{ID: repo.ID, Name: repo.Name, Format: repo.Format, Type: repo.Type}
		return match
	}
	if pager, ok := k.store.(spi.ScopedAssetSearchStore); ok {
		if allFull && !q.ExcludeEvidence {
			allowed = nil
		}
		return pager.SearchScopedAssetsPage(ctx, spi.ScopedAssetSearch{
			Presentations: presentations, Scopes: scopes, Filters: q.AssetSearchFilters, Limit: q.Limit, Offset: q.Offset, Allow: allowed,
			Bounded: q.Bounded, Cursor: q.Cursor, CursorScope: searchCursorScope(actor, q),
		})
	}
	if q.Bounded {
		return spi.ScopedAssetSearchPage{}, domain.InvalidState("cursor search is unavailable")
	}
	if pager, ok := k.store.(interface {
		SearchAssetsPage(context.Context, []domain.RepoID, spi.AssetSearchFilters, int, int, func(domain.RepoID, string) bool) ([]spi.AssetSearchMatch, int64, error)
	}); ok {
		if allFull && !q.ExcludeEvidence && len(q.PrimaryPathPrefixes) == 0 {
			allowed = nil
		}
		matches, total, err := pager.SearchAssetsPage(ctx, ids, q.AssetSearchFilters, q.Limit, q.Offset, allowed)
		if err != nil {
			return spi.ScopedAssetSearchPage{}, err
		}
		for i := range matches {
			matches[i] = withRepository(matches[i])
		}
		return spi.ScopedAssetSearchPage{Items: matches, Total: total}, nil
	}
	if q.VersionFirst {
		return spi.ScopedAssetSearchPage{}, domain.InvalidState("version ordering is unavailable")
	}
	err = k.store.SearchAssets(ctx, ids, q.AssetSearchFilters, func(match spi.AssetSearchMatch) {
		if !allowed(match.Asset.RepoID, match.Asset.Path) {
			return
		}
		if total >= int64(q.Offset) && len(items) < q.Limit {
			items = append(items, withRepository(match))
		}
		total++
	})
	if err != nil {
		return spi.ScopedAssetSearchPage{}, err
	}
	return spi.ScopedAssetSearchPage{Items: items, Total: total}, nil
}

func searchCursorScope(actor domain.Principal, q SearchAssetsQuery) string {
	key, _ := json.Marshal(struct {
		Actor              domain.UserID
		PublishRepo        domain.RepoID
		Role               domain.Role
		Authenticated      bool
		Format, Repository string
		Filters            spi.AssetSearchFilters
	}{actor.UserID, actor.PublishRepoID, actor.Role, actor.Authenticated, q.Format, q.Repository, q.AssetSearchFilters})
	return fmt.Sprintf("asset-search-cursor/v2/%x", sha256.Sum256(key))
}

// A single literal path comparison can be narrowed without evaluating a
// selector in SQL. All other selector expressions remain application checks.
var literalSelectorPath = regexp.MustCompile(`^\s*path\s*(=\^|==)\s*(?:"([^"\\]+)"|'([^'\\]+)')\s*$`)

func (k *Kernel) searchPathRules(repo domain.Repository, grants []domain.Grant) []spi.AssetSearchGrantPath {
	var driver spi.FormatDriver
	if k.formats != nil {
		driver, _ = k.formats.Get(repo.Format)
	}
	equivalence, _ := driver.(spi.SearchPathPrefixEquivalence)
	var rules []spi.AssetSearchGrantPath
	for _, grant := range grants {
		switch grant.Permission {
		case domain.PermRead, domain.PermWrite, domain.PermAdmin:
		default:
			continue
		}
		var rule spi.AssetSearchGrantPath
		if grant.SelectorID != nil {
			if match := literalSelectorPath.FindStringSubmatch(grant.SelectorExpression); match != nil {
				rule.Selector = &spi.AssetSearchPathRule{Value: match[2] + match[3], Canonical: true, Exact: match[1] == "=="}
			}
		}
		// Coordinate matches remain in the application unless the driver can
		// prove that the selected paths also satisfy the literal prefix.
		if grant.PathPrefix != "" && (driver == nil ||
			rule.Selector != nil && equivalence != nil && equivalence.SearchPathPrefixEquivalent(grant.PathPrefix, rule.Selector.Value)) {
			prefix, wildcard := strings.CutSuffix(grant.PathPrefix, "*")
			rule.Prefixes = literalGrantRules(prefix, wildcard || strings.HasSuffix(grant.PathPrefix, "/"), false)
			if strings.Contains(grant.PathPrefix, ".") && !strings.Contains(grant.PathPrefix, "/") {
				folded := strings.ReplaceAll(prefix, ".", "/")
				rule.Prefixes = append(rule.Prefixes, literalGrantRules(folded, wildcard || strings.HasSuffix(folded, "/"), true)...)
			}
		}
		if rule.Selector == nil && len(rule.Prefixes) == 0 {
			return nil
		}
		rules = append(rules, rule)
	}
	return rules
}

func literalGrantRules(prefix string, prefixOnly, dotStyle bool) []spi.AssetSearchPathRule {
	rule := spi.AssetSearchPathRule{Value: prefix, DotStyle: dotStyle}
	if prefixOnly {
		return []spi.AssetSearchPathRule{rule}
	}
	rule.Exact = true
	return []spi.AssetSearchPathRule{rule, {Value: prefix + "/", DotStyle: dotStyle}}
}

func (k *Kernel) searchRepositories(ctx context.Context, q SearchAssetsQuery) ([]domain.Repository, error) {
	if q.Repository == "" {
		return k.store.ListRepositories(ctx, q.Format, "")
	}
	var repos []domain.Repository
	repo, err := k.store.GetRepositoryByName(ctx, q.Repository)
	if err == nil {
		repos = append(repos, repo)
	} else if !domain.IsCode(err, domain.ErrCodeNotFound) {
		return nil, err
	}
	// A legal repository name can itself be another repository's UUID.
	if id, err := domain.ParseRepoID(q.Repository); err == nil && id != repo.ID {
		other, err := k.store.GetRepository(ctx, id)
		if err == nil {
			repos = append(repos, other)
		} else if !domain.IsCode(err, domain.ErrCodeNotFound) {
			return nil, err
		}
	}
	return repos, nil
}
