package spi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

// BlobDigest holds verified cryptographic digests computed in a single streaming pass.
type BlobDigest struct {
	SHA256    string
	SHA512    string
	SHA1      string
	MD5       string
	SizeBytes int64
}

// BlobStore is the pluggable physical object storage interface (fs, s3, ...).
type BlobStore interface {
	Driver() string
	// Put streams data into content-addressed storage, returning verified digests.
	// Implementations MUST guarantee atomic visibility (no partial reads).
	Put(ctx context.Context, r io.Reader) (BlobDigest, error)
	// Open returns a reader for the blob at its physical object key.
	Open(ctx context.Context, objectKey string) (io.ReadCloser, error)
	// Exists checks whether the blob is physically present.
	Exists(ctx context.Context, objectKey string) (bool, error)
	// Delete removes a blob when no longer referenced. Drivers that register
	// backend identities must validate the claim with CheckBlobDeletionIdentity
	// against the actual destination before issuing I/O.
	Delete(ctx context.Context, objectKey string) error
	// Health verifies backend connectivity/writability.
	Health(ctx context.Context) error
}

// KeyedBlobStore stages and hashes the entire body before calling prepare once.
// An empty key skips the physical write. A nonempty key belongs to this write only.
type KeyedBlobStore interface {
	PutWithKey(context.Context, io.Reader, func(BlobDigest) (string, error)) (BlobDigest, error)
}

// BlobWriteStore commits an immutable generation or reuses a live digest. The
// intent persists before the physical write and remains discoverable on failure.
type BlobWriteStore interface {
	PrepareBlobWrite(ctx context.Context, candidate domain.Blob, missing *domain.Blob) (domain.Blob, error)
	RenewBlobWriteLease(context.Context, domain.BlobID) error
	CommitBlobWrite(ctx context.Context, candidate domain.Blob, missing *domain.Blob) (domain.Blob, error)
	ConfirmUnpublishedBlobWrite(context.Context, domain.BlobID) error
}

// PublicationBlobWriteStore registers a staged generation in the active catalog
// transaction. The caller retains responsibility for releasing unused intents.
type PublicationBlobWriteStore interface {
	BlobWriteStore
	CommitBlobWriteInPublication(context.Context, domain.Blob, *domain.Blob) (domain.Blob, error)
}

// Bound physical writes and allow a quiet interval for an ambiguous storage response.
const (
	BlobWriteLease        = time.Minute
	BlobWriteMaxDuration  = 24 * time.Hour
	BlobWriteCleanupGrace = time.Minute
)

type BlobObjectKeyLookup interface {
	LookupBlobObjectKey(context.Context, domain.PoolID, string) (string, error)
}

var blobKeyPattern = regexp.MustCompile(`^[a-f0-9]{64}([a-f0-9]{32})?$`)

// ValidBlobKey accepts legacy digest keys and digest-prefixed generation keys.
func ValidBlobKey(key string) bool { return blobKeyPattern.MatchString(key) }

// IsGenerationKey excludes the legacy digest-only namespace.
func IsGenerationKey(key string) bool { return len(key) == 96 && ValidBlobKey(key) }

type GenerationObject struct {
	Key       string
	SizeBytes int64
}

// GenerationObjectInventory walks only ordinary generation objects modified
// before the cutoff. The caller may stop enumeration by returning an error.
// An inventoried directory or bucket must belong to the same Arka database.
type GenerationObjectInventory interface {
	WalkGenerationObjects(ctx context.Context, before time.Time, visit func(GenerationObject) error) error
}

// PresignableBlobStore is an optional BlobStore capability for generating
// time-limited direct download URLs (e.g. RustFS / S3 SigV4 presigned GET).
type PresignableBlobStore interface {
	PresignGet(ctx context.Context, objectKey string, ttl time.Duration) (string, error)
}

// RangeBlobStore is an optional BlobStore capability for reading an inclusive
// byte range [start, end] directly from storage without fetching the entire blob.
type RangeBlobStore interface {
	OpenRange(ctx context.Context, objectKey string, start, end int64) (io.ReadCloser, error)
}

// InternalRedirectBlobStore supplies a reverse-proxy target for an authorized
// blob download. A false result requests normal streaming.
type InternalRedirectBlobStore interface {
	InternalRedirect(objectKey string) (header, value string, ok bool)
}

// BlobStoreFactory constructs a BlobStore from pool JSON configuration.
type BlobStoreFactory func(ctx context.Context, config json.RawMessage) (BlobStore, error)

// BlobBackendIdentity fingerprints a driver and its physical location. Callers
// must supply only location components, never credentials or a raw pool config.
func BlobBackendIdentity(driver string, location ...string) string {
	encoded, _ := json.Marshal(append([]string{driver}, location...))
	return fmt.Sprintf("%x", sha256.Sum256(encoded))
}

// BlobEndpointIdentity normalizes the address of an HTTP endpoint, omitting
// user information and query parameters. Drivers supply their actual request path.
func BlobEndpointIdentity(u *url.URL) string {
	if u == nil || u.Hostname() == "" {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	host, port := strings.ToLower(u.Hostname()), u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	switch {
	case port != "":
		host = net.JoinHostPort(host, port)
	case strings.Contains(host, ":"):
		host = "[" + host + "]"
	}
	path := u.EscapedPath()
	if path != "" && !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return scheme + "://" + host + path
}

type blobDeletionIdentityKey struct{}
type blobDeletionGuardKey struct{}

// WithBlobDeletionIdentity carries the claim through the usual BlobStore
// wrappers to the driver that owns the physical destination.
func WithBlobDeletionIdentity(ctx context.Context, identity string) context.Context {
	if identity == "" {
		return ctx
	}
	return context.WithValue(ctx, blobDeletionIdentityKey{}, identity)
}

func BlobDeletionIdentity(ctx context.Context) string {
	identity, _ := ctx.Value(blobDeletionIdentityKey{}).(string)
	return identity
}

// WithBlobDeletionGuard attaches a final check to the driver's physical
// deletion boundary. Its owner retains any coordination it acquires until
// the storage call returns.
func WithBlobDeletionGuard(ctx context.Context, guard func(context.Context) error) context.Context {
	return context.WithValue(ctx, blobDeletionGuardKey{}, guard)
}

func CheckBlobDeletionIdentity(ctx context.Context, actual string) error {
	if expected := BlobDeletionIdentity(ctx); expected != "" && expected != actual {
		return domain.InvalidState("blob deletion backend no longer matches the claimed location")
	}
	if guard, ok := ctx.Value(blobDeletionGuardKey{}).(func(context.Context) error); ok {
		return guard(ctx)
	}
	return nil
}

type BlobBackendIdentityResolver func(json.RawMessage) string
type BlobBackendAliasResolver func(json.RawMessage) []string

type blobStoreDriver struct {
	factory  BlobStoreFactory
	identity BlobBackendIdentityResolver
	aliases  BlobBackendAliasResolver
}

// BlobStoreRegistry maps storage driver names ("fs", "s3") to factories.
type BlobStoreRegistry struct {
	mu      sync.RWMutex
	drivers map[string]blobStoreDriver
}

func NewBlobStoreRegistry() *BlobStoreRegistry {
	return &BlobStoreRegistry{drivers: make(map[string]blobStoreDriver)}
}

func (r *BlobStoreRegistry) MustRegister(driver string, factory BlobStoreFactory) {
	r.MustRegisterWithIdentity(driver, factory, nil)
}

func (r *BlobStoreRegistry) MustRegisterWithIdentity(driver string, factory BlobStoreFactory, identity BlobBackendIdentityResolver) {
	r.register(driver, blobStoreDriver{factory: factory, identity: identity})
}

// MustRegisterWithBackendAliases registers extra address forms that can
// overlap for deletion purposes while retaining the client's own fingerprint.
func (r *BlobStoreRegistry) MustRegisterWithBackendAliases(driver string, factory BlobStoreFactory, identity BlobBackendIdentityResolver, aliases BlobBackendAliasResolver) {
	r.register(driver, blobStoreDriver{factory: factory, identity: identity, aliases: aliases})
}

func (r *BlobStoreRegistry) register(driver string, entry blobStoreDriver) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.drivers[driver]; exists {
		panic(fmt.Sprintf("blob store driver %q already registered", driver))
	}
	r.drivers[driver] = entry
}

func (r *BlobStoreRegistry) BackendIdentity(driver string, config json.RawMessage) string {
	if r == nil {
		return ""
	}
	r.mu.RLock()
	resolve := r.drivers[driver].identity
	r.mu.RUnlock()
	if resolve == nil {
		return ""
	}
	return resolve(config)
}

func (r *BlobStoreRegistry) BackendAliases(driver string, config json.RawMessage) []string {
	r.mu.RLock()
	resolve := r.drivers[driver].aliases
	r.mu.RUnlock()
	if resolve == nil {
		return nil
	}
	return resolve(config)
}

func (r *BlobStoreRegistry) Build(ctx context.Context, driver string, config json.RawMessage) (BlobStore, error) {
	r.mu.RLock()
	entry, ok := r.drivers[driver]
	r.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("unknown blob store driver %q", driver)
	}
	return entry.factory(ctx, config)
}
