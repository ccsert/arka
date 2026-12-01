package spi

import (
	"context"
	"encoding/json"
	"io"
	"strconv"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

type MetadataCatalogRevision struct {
	Value   string
	Expires time.Time
}

type MetadataCatalogRuntime interface {
	MetadataCatalogRevision(context.Context, domain.RepoID, domain.Principal) (MetadataCatalogRevision, error)
	MetadataCatalogRepository(context.Context, domain.Repository, domain.Principal) (domain.Repository, error)
	MetadataCatalogScope(context.Context) string
	CacheMetadataMembers(context.Context, string, time.Time, func() ([]MetadataMember, int, error)) ([]MetadataMember, error)
	CacheMetadataLookup(context.Context, string, func() (domain.Asset, int, time.Time, error)) (domain.Asset, error)
	MetadataProxyExpiry(domain.Repository, domain.Asset, ProxyCacheOptions) time.Time
	MetadataProxyMissExpiry(context.Context, domain.Repository, string) time.Time
	CacheMetadataInventory(context.Context, string, time.Time, func() (MetadataInventory, int, error)) (MetadataInventory, error)
}

type MetadataInventory struct {
	Assets   []domain.Asset // immutable after publication
	revision string
}

type metadataCatalogKey struct{}

type metadataCatalog struct {
	runtime   MetadataCatalogRuntime
	repo      domain.RepoID
	actor     string
	revision  MetadataCatalogRevision
	principal domain.Principal
}

// BeginMetadataCatalog pins a revision before reading the live repository and
// its ordered, authorized members. The response must validate it before use.
func BeginMetadataCatalog(ctx context.Context, rt Runtime, req ProtocolRequest) (context.Context, ProtocolRequest, error) {
	c, ok := rt.(MetadataCatalogRuntime)
	if !ok || IsInternalAssetRead(ctx) {
		return ctx, req, nil
	}
	revision, err := c.MetadataCatalogRevision(ctx, req.Repository.ID, req.Principal)
	if err != nil || revision.Value == "" {
		return ctx, req, err
	}
	repo, err := c.MetadataCatalogRepository(ctx, req.Repository, req.Principal)
	if err != nil {
		return ctx, req, err
	}
	req.Repository = repo
	actor, err := json.Marshal(req.Principal)
	if err != nil {
		return ctx, req, err
	}
	return context.WithValue(ctx, metadataCatalogKey{}, &metadataCatalog{c, repo.ID, string(actor), revision, req.Principal}), req, nil
}

// MetadataCatalogCacheKey binds a format-specific subview to its caller and revision.
func MetadataCatalogCacheKey(ctx context.Context, revision *MetadataRevision) (string, time.Time, bool) {
	catalog, _ := ctx.Value(metadataCatalogKey{}).(*metadataCatalog)
	if catalog == nil {
		return "", time.Time{}, false
	}
	revision.Add(catalog.revision.Value, catalog.actor, catalog.repo.String(), catalog.runtime.MetadataCatalogScope(ctx))
	return revision.Key(), catalog.revision.Expires, true
}

type metadataProxyFreshnessKey struct{}

// TrackMetadataProxyFreshness bounds an aggregate by every proxy lookup made
// during its synchronous build, including the preferred paths that were absent.
func TrackMetadataProxyFreshness(ctx context.Context, until time.Time) (context.Context, func() time.Time) {
	return context.WithValue(ctx, metadataProxyFreshnessKey{}, &until), func() time.Time { return until }
}

// RecordMetadataProxyFreshness folds an expiry bound into the nearest tracked
// freshness window in ctx.
func RecordMetadataProxyFreshness(ctx context.Context, fresh time.Time) {
	until, _ := ctx.Value(metadataProxyFreshnessKey{}).(*time.Time)
	if until == nil || fresh.IsZero() {
		return
	}
	if until.IsZero() || fresh.Before(*until) {
		*until = fresh
	}
}

func observeMetadataProxyFreshness(ctx context.Context, rt MetadataCatalogRuntime, repo domain.Repository, path string, opts ProxyCacheOptions, asset domain.Asset, err error) {
	until, _ := ctx.Value(metadataProxyFreshnessKey{}).(*time.Time)
	if until == nil {
		return
	}
	fresh := rt.MetadataProxyExpiry(repo, asset, opts)
	if domain.IsCode(err, domain.ErrCodeNotFound) {
		fresh = rt.MetadataProxyMissExpiry(ctx, repo, path)
		if fresh.IsZero() {
			fresh = time.Now() // Reprobe misses without an upstream negative TTL.
		}
	}
	if !fresh.IsZero() && (until.IsZero() || fresh.Before(*until)) {
		*until = fresh
	}
}

// CheckMetadataCatalog rejects a view assembled across a mutation or expiry.
func CheckMetadataCatalog(ctx context.Context) error {
	catalog, _ := ctx.Value(metadataCatalogKey{}).(*metadataCatalog)
	if catalog == nil {
		return nil
	}
	current, err := catalog.runtime.MetadataCatalogRevision(ctx, catalog.repo, catalog.principal)
	if err != nil {
		return err
	}
	if current.Value != catalog.revision.Value || !current.Expires.IsZero() && !time.Now().Before(current.Expires) {
		return domain.Conflict("metadata catalog changed during read")
	}
	return nil
}

// CatalogInventory shares a frozen visible inventory and its digest. A hot
// request does not iterate assets even to rebuild the rendered-cache key.
func (m MetadataMember) CatalogInventory(ctx context.Context, rt Runtime, rev *MetadataRevision, prefix, selection string, include func(string) bool) ([]domain.Asset, error) {
	catalog, _ := ctx.Value(metadataCatalogKey{}).(*metadataCatalog)
	build := func() (MetadataInventory, int, error) {
		inventory := m.Inventory
		if catalog != nil {
			inventory = m.batchInventory
		}
		assets, err := inventory(ctx, rt, prefix, include)
		if err != nil {
			return MetadataInventory{}, 0, err
		}
		fingerprint := NewMetadataRevision(m.Repository, selection)
		size := 0
		for _, asset := range assets {
			fingerprint.Asset(asset)
			size += len(asset.Path) + len(asset.ContentType) + len(asset.UpstreamETag) + len(asset.SHA256) + len(asset.SHA1) + len(asset.MD5) + 512
		}
		return MetadataInventory{Assets: assets, revision: fingerprint.Key()}, size, nil
	}
	var inventory MetadataInventory
	var err error
	if catalog == nil {
		inventory, _, err = build()
	} else {
		key := NewMetadataRevision(m.Repository, "metadata-inventory")
		key.Add(catalog.revision.Value, catalog.actor, catalog.repo.String(), prefix, selection, strconv.FormatBool(m.groupFull), strconv.FormatBool(m.memberFull))
		inventory, err = catalog.runtime.CacheMetadataInventory(ctx, key.Key(), catalog.revision.Expires, build)
	}
	if err == nil {
		rev.Add("inventory", inventory.revision)
	}
	return inventory.Assets, err
}

type metadataPathReader interface {
	MetadataPathRead(context.Context, domain.Principal, domain.Repository) (func(string) (bool, error), error)
}

type metadataDownloadBatch interface {
	EvaluateMetadataDownloads(context.Context, domain.Repository, []domain.Asset, func(int, error) error) error
}

func (m MetadataMember) inventoryVisibility(ctx context.Context, rt Runtime) (func(string) (bool, error), error) {
	reader, ok := rt.(metadataPathReader)
	if !ok {
		return func(path string) (bool, error) { return m.visible(ctx, rt, path) }, nil
	}
	var checks []func(string) (bool, error)
	if m.req.Repository.Type == domain.RepoTypeGroup && !m.groupFull {
		check, err := reader.MetadataPathRead(ctx, m.req.Principal, m.req.Repository)
		if err != nil {
			return nil, err
		}
		checks = append(checks, check)
	}
	if !m.memberFull || m.Repository.Type == domain.RepoTypeProxy {
		check, err := reader.MetadataPathRead(ctx, m.req.Principal, m.Repository)
		if err != nil {
			return nil, err
		}
		checks = append(checks, check)
	}
	return func(path string) (bool, error) {
		for _, check := range checks {
			if visible, err := check(path); err != nil || !visible {
				return false, err
			}
		}
		return true, nil
	}, nil
}

func checkMetadataDownloads(ctx context.Context, rt Runtime, repo domain.Repository, assets []domain.Asset) error {
	if IsInternalAssetRead(ctx) || len(assets) == 0 {
		return nil
	}
	return evaluateMetadataDownloads(ctx, rt, repo, assets, func(_ int, err error) error { return err })
}

func evaluateMetadataDownloads(ctx context.Context, rt Runtime, repo domain.Repository, assets []domain.Asset, consume func(int, error) error) error {
	if len(assets) == 0 {
		return nil
	}
	if batch, ok := rt.(metadataDownloadBatch); ok {
		return batch.EvaluateMetadataDownloads(ctx, repo, assets, consume)
	}
	guard, _ := rt.(DownloadGuard)
	for i, a := range assets {
		var err error
		if guard != nil {
			err = guard.CheckDownload(ctx, repo, a)
		}
		if err := consume(i, err); err != nil {
			return err
		}
	}
	return nil
}

type metadataProxyAssets interface {
	MetadataProxyAssets(context.Context, domain.Repository, []string) (map[string]domain.Asset, error)
}

// ProxyEntriesVisible applies the same path and cached-asset guard checks as
// ProxyEntryVisible, batching evidence when the runtime supports it.
func (m MetadataMember) ProxyEntriesVisible(ctx context.Context, rt Runtime, paths []string) ([]bool, error) {
	lookup, ok := rt.(metadataProxyAssets)
	visible := make([]bool, len(paths))
	if !ok {
		for i, path := range paths {
			allowed, err := m.ProxyEntryVisible(ctx, rt, path)
			if err != nil {
				return nil, err
			}
			visible[i] = allowed
		}
		return visible, nil
	}
	ctx = WithoutRoutingQuery(ctx, rt)
	check, err := m.inventoryVisibility(ctx, rt)
	if err != nil {
		return nil, err
	}
	var candidates []string
	var positions []int
	for i, path := range paths {
		allowed, err := check(path)
		if err != nil {
			return nil, err
		}
		if allowed {
			candidates = append(candidates, path)
			positions = append(positions, i)
		}
	}
	if len(candidates) == 0 {
		return visible, nil
	}
	cached, err := lookup.MetadataProxyAssets(ctx, m.Repository, candidates)
	if err != nil {
		return nil, err
	}
	var assets []domain.Asset
	var foundAt []int
	for i, path := range candidates {
		a, found := cached[path]
		if !found {
			visible[positions[i]] = true
		} else if !a.ID.IsZero() {
			assets = append(assets, a)
			foundAt = append(foundAt, positions[i])
		}
	}
	err = evaluateMetadataDownloads(ctx, rt, m.Repository, assets, func(i int, err error) error {
		if domain.IsCode(err, domain.ErrCodeForbidden) || domain.IsCode(err, domain.ErrCodeQuarantined) && len(m.Repository.GroupAncestors) == 0 {
			return nil
		}
		visible[foundAt[i]] = err == nil
		return err
	})
	return visible, err
}

// OpenCatalogInput opens a byte source from an already guarded inventory.
// The digest check and final catalog revision fence cover concurrent replacement.
func OpenCatalogInput(ctx context.Context, rt Runtime, repo domain.Repository, asset domain.Asset) (io.ReadCloser, error) {
	if catalog, _ := ctx.Value(metadataCatalogKey{}).(*metadataCatalog); catalog != nil {
		ctx = WithInternalAssetRead(ctx)
	}
	return OpenMetadataInput(ctx, rt, repo, asset)
}
