package spi

import (
	"bytes"
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

// RevisionCache retains immutable materializations, bounded by entries, bytes
// and age. A flight runs inline in its first request; waiters can cancel independently.
type RevisionCache[T any] struct {
	mu      sync.Mutex
	entries map[string]*list.Element
	lru     list.List
	bytes   int
	flights map[string]*metadataFlight[T]
}

type metadataFlight[T any] struct {
	done  chan struct{}
	value T
	err   error
}
type revisionEntry[T any] struct {
	key     string
	value   T
	size    int
	expires time.Time
}

func (c *RevisionCache[T]) Get(ctx context.Context, key string, build func() (T, int, error)) (T, error) {
	return c.GetUntil(ctx, key, time.Time{}, build)
}

// GetUntil bounds reuse by an externally supplied policy or freshness boundary.
func (c *RevisionCache[T]) GetUntil(ctx context.Context, key string, until time.Time, build func() (T, int, error)) (T, error) {
	return c.GetExpiring(ctx, key, func() (T, int, time.Time, error) {
		value, size, err := build()
		return value, size, until, err
	})
}

// GetExpiring allows a build to report the first time its result can change.
func (c *RevisionCache[T]) GetExpiring(ctx context.Context, key string, build func() (T, int, time.Time, error)) (T, error) {
	const maxBytes = 32 << 20
	const maxEntries = 256
	c.mu.Lock()
	if e := c.entries[key]; e != nil {
		v := e.Value.(revisionEntry[T])
		if time.Now().Before(v.expires) {
			c.lru.MoveToFront(e)
			c.mu.Unlock()
			return v.value, nil
		}
		c.remove(e)
	}
	if flight := c.flights[key]; flight != nil {
		c.mu.Unlock()
		select {
		case <-flight.done:
			return flight.value, flight.err
		case <-ctx.Done():
			var zero T
			return zero, ctx.Err()
		}
	}
	if c.flights == nil {
		c.flights = make(map[string]*metadataFlight[T])
		c.entries = make(map[string]*list.Element)
	}
	flight := &metadataFlight[T]{done: make(chan struct{})}
	c.flights[key] = flight
	c.mu.Unlock()
	// Always release waiters, including when a renderer panics and HTTP recovers it.
	defer func() {
		c.mu.Lock()
		delete(c.flights, key)
		close(flight.done)
		c.mu.Unlock()
	}()
	flight.err = domain.Internal("metadata build interrupted", nil)
	v, size, until, err := build()
	expires := time.Now().Add(5 * time.Minute)
	if !until.IsZero() && until.Before(expires) {
		expires = until
	}
	if err == nil && size <= maxBytes && time.Now().Before(expires) {
		c.mu.Lock()
		for c.lru.Len() >= maxEntries || size+c.bytes > maxBytes {
			c.remove(c.lru.Back())
		}
		c.entries[key] = c.lru.PushFront(revisionEntry[T]{key, v, size, expires})
		c.bytes += size
		c.mu.Unlock()
	}
	flight.value, flight.err = v, err
	return v, err
}
func (c *RevisionCache[T]) remove(e *list.Element) {
	v := e.Value.(revisionEntry[T])
	delete(c.entries, v.key)
	c.bytes -= v.size
	c.lru.Remove(e)
}

type MetadataFile struct {
	Data []byte
	ETag string
}

func NewMetadataFile(b []byte) MetadataFile {
	return MetadataFile{b, fmt.Sprintf(`"%x"`, sha256.Sum256(b))}
}
func (f MetadataFile) Serve(w http.ResponseWriter, r *http.Request, media string) {
	w.Header().Set("Content-Type", media)
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("ETag", f.ETag)
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(f.Data))
}

type MetadataFileCache struct{ RevisionCache[MetadataFile] }

func (c *MetadataFileCache) File(ctx context.Context, key string, build func() ([]byte, error)) (MetadataFile, error) {
	return c.FileUntil(ctx, key, time.Time{}, build)
}

func (c *MetadataFileCache) FileUntil(ctx context.Context, key string, until time.Time, build func() ([]byte, error)) (MetadataFile, error) {
	return c.GetUntil(ctx, key, until, func() (MetadataFile, int, error) {
		raw, err := build()
		if err != nil {
			return MetadataFile{}, 0, err
		}
		return NewMetadataFile(raw), len(raw), nil
	})
}

// MetadataRevision hashes ordered, length-delimited inputs; never retain raw upstream credentials in cache keys.
type MetadataRevision struct {
	h   hash.Hash
	buf []byte
}

func NewMetadataRevision(repo domain.Repository, logical string) *MetadataRevision {
	v := &MetadataRevision{h: sha256.New()}
	v.Add("metadata-v1", logical)
	v.Repository(repo)
	return v
}
func (v *MetadataRevision) Add(fields ...string) {
	v.buf = v.buf[:0]
	for _, field := range fields {
		v.buf = binary.BigEndian.AppendUint64(v.buf, uint64(len(field)))
		v.buf = append(v.buf, field...)
	}
	v.h.Write(v.buf)
}
func (v *MetadataRevision) Repository(r domain.Repository) {
	for _, group := range r.GroupAncestors {
		v.Add("ancestor", group.ID.String(), group.UpdatedAt.UTC().Format(time.RFC3339Nano))
		for _, id := range group.MemberIDs {
			v.Add("member", id.String())
		}
	}
	upstream, _ := json.Marshal(r.Upstream)
	v.Add("repo", r.ID.String(), r.Name, string(r.Type), r.Format, r.PoolID.String(), string(r.FormatConfig), string(upstream), r.UpdatedAt.UTC().Format(time.RFC3339Nano))
}
func (v *MetadataRevision) Asset(a domain.Asset) {
	v.Add("asset", a.Path, a.SHA256, a.SHA1, a.MD5)
	v.buf = append(v.buf[:0], a.ID.UUID[:]...)
	v.buf = binary.BigEndian.AppendUint64(v.buf, uint64(a.SizeBytes))
	for _, t := range []time.Time{a.CreatedAt, a.UpdatedAt} {
		v.buf = binary.BigEndian.AppendUint64(v.buf, uint64(t.Unix()))
		v.buf = binary.BigEndian.AppendUint32(v.buf, uint32(t.Nanosecond()))
	}
	v.h.Write(v.buf)
}
func (v *MetadataRevision) Key() string { return hex.EncodeToString(v.h.Sum(nil)) }

type MetadataMember struct {
	Repository            domain.Repository
	Full                  bool // both the addressed repository and member permit an unscoped read
	groupFull, memberFull bool
	req                   ProtocolRequest
}

func metadataFullRead(ctx context.Context, rt Runtime, req ProtocolRequest, repo domain.Repository) (bool, error) {
	err := rt.Authorize(ProtocolAssetContext(ctx, rt, repo, ""), req.Principal, repo, domain.PermRead)
	if domain.IsCode(err, domain.ErrCodeForbidden) {
		return false, nil
	}
	return err == nil, err
}

func MetadataMembers(ctx context.Context, rt Runtime, req ProtocolRequest) ([]MetadataMember, error) {
	catalog, _ := ctx.Value(metadataCatalogKey{}).(*metadataCatalog)
	if catalog == nil || req.Repository.Type != domain.RepoTypeGroup {
		return resolveMetadataMembers(ctx, rt, req)
	}
	key := NewMetadataRevision(req.Repository, "metadata-members")
	key.Add(req.RelPath)
	cacheKey, expiry, _ := MetadataCatalogCacheKey(ctx, key)
	return catalog.runtime.CacheMetadataMembers(ctx, cacheKey, expiry, func() ([]MetadataMember, int, error) {
		members, err := resolveMetadataMembers(ctx, rt, req)
		size := 0
		for _, member := range members {
			size += metadataRepositorySize(member.Repository)
			for _, group := range member.Repository.GroupAncestors {
				size += metadataRepositorySize(group)
			}
		}
		return members, size, err
	})
}

func metadataRepositorySize(repo domain.Repository) int {
	upstream, _ := json.Marshal(repo.Upstream)
	return 512 + len(repo.Name) + len(repo.Description) + len(repo.FormatConfig) + len(upstream) + 16*len(repo.MemberIDs)
}

func resolveMetadataMembers(ctx context.Context, rt Runtime, req ProtocolRequest) ([]MetadataMember, error) {
	repos := []domain.Repository{req.Repository}
	groupFull, err := metadataFullRead(ctx, rt, req, req.Repository)
	if err != nil {
		return nil, err
	}
	if req.Repository.Type == domain.RepoTypeGroup {
		repos, err = rt.ResolveGroupMembers(ctx, req.Repository, req.Principal)
		if err != nil {
			return nil, err
		}
	}
	members := make([]MetadataMember, 0, len(repos))
	for _, repo := range repos {
		full := groupFull
		if req.Repository.Type == domain.RepoTypeGroup {
			full, err = metadataFullRead(ctx, rt, req, repo)
			if err != nil {
				return nil, err
			}
		}
		members = append(members, MetadataMember{Repository: repo, Full: full && groupFull, memberFull: full, groupFull: groupFull, req: req})
	}
	return members, nil
}

// MaintenanceMetadataMember is for an already authorized hosted reindex job.
func MaintenanceMetadataMember(repo domain.Repository) MetadataMember {
	return MetadataMember{Repository: repo, Full: true, memberFull: true, groupFull: true}
}

func (m MetadataMember) visible(ctx context.Context, rt Runtime, path string) (bool, error) {
	check := func(repo domain.Repository) (bool, error) {
		err := rt.Authorize(ProtocolAssetContext(ctx, rt, repo, path), m.req.Principal, repo, domain.PermRead)
		if domain.IsCode(err, domain.ErrCodeForbidden) {
			return false, nil
		}
		return err == nil, err
	}
	if m.req.Repository.Type == domain.RepoTypeGroup && !m.groupFull {
		if ok, err := check(m.req.Repository); !ok {
			return false, err
		}
	}
	if !m.memberFull || m.Repository.Type == domain.RepoTypeProxy {
		return check(m.Repository)
	}
	return true, nil
}

// Inventory takes the authorization and quarantine decisions before cache lookup.
// Renderers iterate this same slice; a second unscoped walk could render a different view.
func (m MetadataMember) Inventory(ctx context.Context, rt Runtime, prefix string, include func(string) bool) ([]domain.Asset, error) {
	ctx = WithoutRoutingQuery(ctx, rt)
	var assets []domain.Asset
	err := WalkRepositoryAssets(ctx, rt, m.Repository.ID, prefix, func(a domain.Asset) error {
		if !strings.HasPrefix(a.Path, prefix) || include != nil && !include(a.Path) {
			return nil
		}
		if ok, err := m.visible(ctx, rt, a.Path); !ok || err != nil {
			return err
		}
		if guard, ok := rt.(DownloadGuard); ok && !IsInternalAssetRead(ctx) {
			if err := guard.CheckDownload(ctx, m.Repository, a); err != nil {
				return err
			}
		}
		assets = append(assets, a)
		return nil
	})
	slices.SortFunc(assets, func(a, b domain.Asset) int { return strings.Compare(a.Path, b.Path) })
	return assets, err
}

// batchInventory loads grants and download evidence for the selected assets.
func (m MetadataMember) batchInventory(ctx context.Context, rt Runtime, prefix string, include func(string) bool) ([]domain.Asset, error) {
	ctx = WithoutRoutingQuery(ctx, rt)
	visible, err := m.inventoryVisibility(ctx, rt)
	if err != nil {
		return nil, err
	}
	var assets []domain.Asset
	err = WalkRepositoryAssets(ctx, rt, m.Repository.ID, prefix, func(a domain.Asset) error {
		if !strings.HasPrefix(a.Path, prefix) || include != nil && !include(a.Path) {
			return nil
		}
		if ok, err := visible(a.Path); !ok || err != nil {
			return err
		}
		assets = append(assets, a)
		return nil
	})
	if err != nil {
		return nil, err
	}
	err = checkMetadataDownloads(ctx, rt, m.Repository, assets)
	slices.SortFunc(assets, func(a, b domain.Asset) int { return strings.Compare(a.Path, b.Path) })
	return assets, err
}

// ProxyEntryVisible checks an advertised upstream resource before it has a
// local blob, and rechecks the guard for entries which are already cached.
func (m MetadataMember) ProxyEntryVisible(ctx context.Context, rt Runtime, path string) (bool, error) {
	ctx = WithoutRoutingQuery(ctx, rt)
	if ok, err := m.visible(ctx, rt, path); err != nil || !ok {
		return false, err
	}
	_, err := CheckDownloadAllowed(ctx, rt, m.Repository, path)
	if domain.IsCode(err, domain.ErrCodeNotFound) {
		return true, nil
	}
	if domain.IsCode(err, domain.ErrCodeQuarantined) && len(m.Repository.GroupAncestors) > 0 {
		// A definite guard denial must terminate an aggregate rather than
		// rediscovering the same content through a less restrictive branch.
		return false, err
	}
	if domain.IsCode(err, domain.ErrCodeForbidden) || domain.IsCode(err, domain.ErrCodeQuarantined) {
		return false, nil
	}
	return err == nil, err
}

// Lookup shares an authorized upstream input only while the catalog revision
// and the proxy freshness period both remain valid.
func (m MetadataMember) Lookup(ctx context.Context, rt Runtime, path string, opts ProxyCacheOptions) (domain.Asset, error) {
	catalog, _ := ctx.Value(metadataCatalogKey{}).(*metadataCatalog)
	if catalog == nil || m.Repository.Type != domain.RepoTypeProxy {
		return m.lookup(ctx, rt, path, opts)
	}
	key := NewMetadataRevision(m.Repository, "metadata-lookup")
	key.Add(path, opts.ContentType, strconv.FormatBool(opts.Mutable), strconv.FormatInt(opts.MaxBytes, 10))
	key.Add(opts.UpstreamPaths...)
	headers, _ := json.Marshal(opts.Headers)
	key.Add(opts.ExpectedSHA256, string(headers))
	cacheKey, deadline, _ := MetadataCatalogCacheKey(ctx, key)
	asset, err := catalog.runtime.CacheMetadataLookup(ctx, cacheKey, func() (domain.Asset, int, time.Time, error) {
		a, err := m.lookup(ctx, rt, path, opts)
		proxyExpiry := catalog.runtime.MetadataProxyExpiry(m.Repository, a, opts)
		if domain.IsCode(err, domain.ErrCodeNotFound) {
			proxyExpiry = catalog.runtime.MetadataProxyMissExpiry(ctx, m.Repository, path)
			if !proxyExpiry.IsZero() {
				err = nil
			}
		}
		if err != nil {
			return a, 0, time.Time{}, err
		}
		if !proxyExpiry.IsZero() && (deadline.IsZero() || proxyExpiry.Before(deadline)) {
			deadline = proxyExpiry
		}
		return a, 512 + len(a.Path) + len(a.UpstreamETag) + len(a.ContentType), deadline, nil
	})
	if err == nil && asset.ID.IsZero() {
		err = domain.NotFound("upstream metadata not found")
	}
	observeMetadataProxyFreshness(ctx, catalog.runtime, m.Repository, path, opts, asset, err)
	return asset, err
}

func (m MetadataMember) lookup(ctx context.Context, rt Runtime, path string, opts ProxyCacheOptions) (domain.Asset, error) {
	if ok, err := m.visible(ctx, rt, path); err != nil {
		return domain.Asset{}, err
	} else if !ok {
		return domain.Asset{}, domain.Forbidden("metadata outside repository grant")
	}
	if m.Repository.Type == domain.RepoTypeProxy {
		_, found, err := ResolveProxyAsset(ctx, rt, m.Repository, path, opts)
		if err != nil {
			return domain.Asset{}, err
		}
		if !found {
			return domain.Asset{}, domain.NotFound("upstream metadata not found")
		}
	}
	return CheckDownloadAllowed(ctx, rt, m.Repository, path)
}

// OpenMetadataInput prevents publishing bytes from a concurrent replacement under the old revision.
func OpenMetadataInput(ctx context.Context, rt Runtime, repo domain.Repository, want domain.Asset) (io.ReadCloser, error) {
	actual, body, err := rt.GetAsset(ctx, repo, want.Path)
	if err != nil {
		return nil, err
	}
	if actual.SHA256 != want.SHA256 {
		body.Close()
		return nil, domain.Conflict("metadata input changed during build")
	}
	return body, nil
}
func ReadMetadataInput(ctx context.Context, rt Runtime, repo domain.Repository, want domain.Asset, limit int64) ([]byte, error) {
	rc, err := OpenMetadataInput(ctx, rt, repo, want)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	var src io.Reader = rc
	if limit > 0 {
		src = http.MaxBytesReader(nil, rc, limit)
	}
	return io.ReadAll(src)
}

// ReindexedAsset accepts a hosted snapshot only when the reindex job marked it
// with this exact visible revision. Legacy, replaced and stale snapshots miss.
func ReindexedAsset(ctx context.Context, rt Runtime, repo domain.Repository, path, revision string) (domain.Asset, bool, error) {
	a, err := rt.HeadAsset(ctx, repo, path)
	if domain.IsCode(err, domain.ErrCodeNotFound) || domain.IsCode(err, domain.ErrCodeForbidden) {
		return domain.Asset{}, false, nil
	}
	if err != nil {
		return domain.Asset{}, false, err
	}
	if a.UpstreamETag != revision || a.SHA256 == "" {
		return a, false, nil
	}
	if g, ok := rt.(DownloadGuard); ok {
		if err := g.CheckDownload(ctx, repo, a); err != nil {
			return a, false, err
		}
	}
	return a, true, nil
}

// StoredFile coalesces guarded reads of a known snapshot. A validator can be
// answered directly from its content digest before opening even the index blob.
func (c *MetadataFileCache) ServeStored(w http.ResponseWriter, r *http.Request, rt Runtime, repo domain.Repository, a domain.Asset, media string, limit int64) error {
	if limit > 0 && a.SizeBytes > limit {
		return domain.UpstreamError("stored metadata exceeds size limit", nil)
	}
	etag := fmt.Sprintf(`"%s"`, a.SHA256)
	if a.SHA256 != "" && ETagMatches(strings.Join(r.Header.Values("If-None-Match"), ","), etag) && r.Header.Get("If-Match") == "" && r.Header.Get("If-Unmodified-Since") == "" {
		if err := CheckMetadataCatalog(r.Context()); err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "private, no-cache")
		w.Header().Set("ETag", etag)
		w.WriteHeader(http.StatusNotModified)
		return nil
	}
	rev := NewMetadataRevision(repo, "stored-file")
	rev.Asset(a)
	file, err := c.File(r.Context(), rev.Key(), func() ([]byte, error) { return ReadMetadataInput(r.Context(), rt, repo, a, limit) })
	if err == nil {
		err = CheckMetadataCatalog(r.Context())
	}
	if err == nil {
		file.Serve(w, r, media)
	}
	return err
}

// CheckMetadataSigningKey avoids caching a signature across a rotation during its build.
func CheckMetadataSigningKey(ctx context.Context, s MetadataSigner, r domain.Repository, expected []byte) error {
	actual, ok, err := s.PublicKeyArmored(ctx, r)
	if err != nil {
		return err
	}
	if !ok || !bytes.Equal(expected, actual) {
		return domain.Conflict("metadata signing key changed during build")
	}
	return nil
}
