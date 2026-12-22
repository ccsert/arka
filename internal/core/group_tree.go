package core

import (
	"context"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type GroupTree struct {
	RepositoryTree
	Members          []domain.Repository
	Merged, HasProxy bool
}

type groupRoute struct {
	priority int
	allowed  func(auth.ResourceScope) bool
}
type groupLeaf struct {
	repo    domain.Repository
	routes  []groupRoute
	routing func(context.Context, string) error
}

// BrowseGroupTree shares one snapshot across the graph, permissions, routing
// rules and files. A leaf may be reachable along multiple differently scoped
// routes, so only discovery links (not resolution routes) are deduplicated.
func (k *Kernel) BrowseGroupTree(ctx context.Context, actor domain.Principal, id domain.RepoID, prefix string, limit int, cursor string) (GroupTree, error) {
	var out GroupTree
	prefix, limit, err := assetTreeParameters(prefix, limit, cursor)
	if err != nil {
		return out, err
	}
	// The listing's cursor, limit and flags are not part of a file download.
	ctx = k.WithoutRoutingQuery(ctx)
	err = k.withReadSnapshot(ctx, func(ctx context.Context) error {
		repo, err := k.store.GetRepository(ctx, id)
		if err != nil {
			return err
		}
		routes, err := k.ResolveGroupMembers(k.ProtocolDiscoveryContext(ctx), repo, actor)
		if err != nil {
			return err
		}
		out.Repository = repo
		out.Prefix = prefix
		var provider spi.GroupFileProvider
		if k.formats != nil {
			driver, _ := k.formats.Get(repo.Format)
			provider, _ = driver.(spi.GroupFileProvider)
		}
		out.Merged = provider != nil
		leaves := make(map[domain.RepoID]*groupLeaf)
		for i, r := range routes {
			leaf := leaves[r.ID]
			if leaf == nil {
				leaf = &groupLeaf{repo: r}
				leaves[r.ID] = leaf
				out.Members = append(out.Members, r)
				if r.Type == domain.RepoTypeProxy {
					out.HasProxy = true
					if out.Merged {
						leaf.routing, err = k.proxyPathCheck(ctx, r.ID)
						if err != nil {
							return err
						}
					}
				}
			}
			if out.Merged {
				check, err := k.auth.RepositoryAccess(ctx, actor, r, domain.PermRead)
				if err != nil {
					return err
				}
				leaf.routes = append(leaf.routes, groupRoute{i, check})
			}
		}
		if !out.Merged || len(leaves) == 0 {
			return nil
		}
		store, ok := k.store.(spi.GroupTreeStore)
		if !ok {
			return domain.InvalidState("group tree unavailable")
		}
		merged := groupTreePage{limit: limit, cursor: cursor}
		err = store.WalkGroupFiles(ctx, repositoryIDs(out.Members), prefix, func(key string, a domain.Asset) error {
			leaf := leaves[a.RepoID]
			if leaf == nil || !auth.ValidResourcePath(a.Path) || !provider.GroupFile(a.Path) {
				return nil
			}
			if leaf.routing != nil {
				err := leaf.routing(ctx, k.canonicalProxyPath(ctx, leaf.repo, a.Path))
				if domain.IsCode(err, domain.ErrCodeForbidden) {
					return nil
				}
				if err != nil {
					return err
				}
			}
			scope := k.AssetScope(leaf.repo, a.Path, nil)
			for _, route := range leaf.routes {
				if route.allowed(scope) {
					merged.add(key, a, route.priority, leaf.repo.Name)
					break
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		out.Page = merged.page
		return nil
	})
	if err != nil {
		return GroupTree{}, err
	}
	return out, nil
}

// Keep at most a page in application memory. Identical full paths are adjacent
// even if the corresponding members have different resolution priorities.
type groupTreePage struct {
	page              spi.AssetTreePage
	limit, priority   int
	cursor, key, path string
}

func (p *groupTreePage) add(key string, a domain.Asset, priority int, source string) {
	if p.key != key {
		p.key = key
		p.page.TotalEntries++
		if key > p.cursor {
			if len(p.page.Entries) == p.limit {
				p.page.HasMore = true
				p.page.NextCursor = p.page.Entries[p.limit-1].Key
			} else {
				p.page.Entries = append(p.page.Entries, spi.AssetTreeEntry{Key: key})
			}
		}
	}
	if key <= p.cursor || p.page.HasMore {
		return
	}
	e := &p.page.Entries[len(p.page.Entries)-1]
	if p.path != a.Path {
		e.ItemCount++
		p.path = a.Path
		p.priority = priority
	} else {
		if strings.HasPrefix(key, "f:") {
			e.OtherSources++
		}
		if priority > p.priority {
			return
		}
		p.priority = priority
	}
	if strings.HasPrefix(key, "f:") {
		e.Asset = a
		e.Source = source
	}
}
