package core

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type RepositoryTree struct {
	Repository domain.Repository
	Prefix     string
	Page       spi.AssetTreePage
}

func (k *Kernel) BrowseRepositoryTree(ctx context.Context, actor domain.Principal, repoID domain.RepoID, prefix string, limit int, cursor string) (RepositoryTree, error) {
	return k.BrowseRepositoryTreeOrdered(ctx, actor, repoID, prefix, limit, cursor, false, "")
}

func (k *Kernel) BrowseRepositoryTreeOrdered(ctx context.Context, actor domain.Principal, repoID domain.RepoID, prefix string, limit int, cursor string, versionOrder bool, focus string) (RepositoryTree, error) {
	prefix, limit, err := assetTreeParameters(prefix, limit, cursor)
	if err != nil {
		return RepositoryTree{}, err
	}
	if focus != "" && (!versionOrder || !auth.ValidResourcePath(focus) || !strings.HasPrefix(focus, prefix)) {
		return RepositoryTree{}, domain.InvalidInput("invalid tree focus")
	}
	repo, err := k.store.GetRepository(ctx, repoID)
	if err != nil {
		return RepositoryTree{}, err
	}
	check, err := k.auth.RepositoryAccess(ctx, actor, repo, domain.PermRead)
	if err != nil {
		return RepositoryTree{}, err
	}
	if !check(auth.ResourceScope{RepoDiscoveryOnly: true}) {
		return RepositoryTree{}, domain.Forbidden("insufficient repository permission")
	}
	var allowedPath func(string) bool
	if !check(auth.ResourceScope{}) {
		allowedPath = func(path string) bool {
			return check(k.AssetScope(repo, path, nil))
		}
	}
	var driver spi.FormatDriver
	if registry := k.Formats(); registry != nil {
		driver, _ = registry.Get(repo.Format)
	}
	if ordering, ok := driver.(spi.AssetTreeOrderProvider); ok {
		if order := ordering.TreeEntryOrder(prefix); order != nil {
			if store, ok := k.store.(spi.OrderedAssetTreeStore); ok {
				page, err := store.BrowseOrderedRepositoryTree(ctx, repoID, prefix, limit, cursor, allowedPath, order, focus)
				return RepositoryTree{Repository: repo, Prefix: prefix, Page: page}, err
			}
			return RepositoryTree{}, domain.InvalidState("version-ordered asset tree is unavailable")
		}
	}
	if versionOrder {
		if store, ok := k.store.(spi.OrderedAssetTreeStore); ok {
			page, err := store.BrowseOrderedRepositoryTree(ctx, repoID, prefix, limit, cursor, allowedPath, spi.PresentationFor(driver).TreeOrder(prefix), focus)
			return RepositoryTree{Repository: repo, Prefix: prefix, Page: page}, err
		}
		return RepositoryTree{}, domain.InvalidState("version-ordered asset tree is unavailable")
	}
	page, err := k.store.BrowseRepositoryTree(ctx, repoID, prefix, limit, cursor, allowedPath)
	return RepositoryTree{Repository: repo, Prefix: prefix, Page: page}, err
}

func assetTreeParameters(prefix string, limit int, cursor string) (string, int, error) {
	if !auth.ValidResourcePath(prefix) {
		return "", 0, domain.InvalidInput("invalid tree prefix")
	}
	prefix = strings.TrimLeft(prefix, "/")
	if prefix != "" && !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	if limit == 0 {
		limit = 200
	}
	if limit < 1 || limit > 500 {
		return "", 0, domain.InvalidInput("tree limit must be between 1 and 500")
	}
	if cursor != "" {
		kind, name, _ := strings.Cut(cursor, ":")
		// The cursor is an ordering key. Preserve literal percent escapes in stored names.
		if (kind != "d" && kind != "f") || name == "" || name == "." || name == ".." ||
			strings.ContainsAny(name, "/\x00") || !utf8.ValidString(name) {
			return "", 0, domain.InvalidInput("invalid tree cursor")
		}
	}
	return prefix, limit, nil
}
