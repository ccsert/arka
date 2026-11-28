package spi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"time"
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
	// Open returns a reader for the blob identified by its hex SHA-256 digest.
	Open(ctx context.Context, sha256Hex string) (io.ReadCloser, error)
	// Exists checks whether the blob is physically present.
	Exists(ctx context.Context, sha256Hex string) (bool, error)
	// Delete removes a blob when no longer referenced.
	Delete(ctx context.Context, sha256Hex string) error
	// Health verifies backend connectivity/writability.
	Health(ctx context.Context) error
}

// PresignableBlobStore is an optional BlobStore capability for generating
// time-limited direct download URLs (e.g. RustFS / S3 SigV4 presigned GET).
type PresignableBlobStore interface {
	PresignGet(ctx context.Context, sha256Hex string, ttl time.Duration) (string, error)
}

// RangeBlobStore is an optional BlobStore capability for reading an inclusive
// byte range [start, end] directly from storage without fetching the entire blob.
type RangeBlobStore interface {
	OpenRange(ctx context.Context, sha256Hex string, start, end int64) (io.ReadCloser, error)
}

// InternalRedirectBlobStore supplies a reverse-proxy target for an authorized
// blob download. A false result requests normal streaming.
type InternalRedirectBlobStore interface {
	InternalRedirect(sha256Hex string) (header, value string, ok bool)
}

// BlobStoreFactory constructs a BlobStore from pool JSON configuration.
type BlobStoreFactory func(ctx context.Context, config json.RawMessage) (BlobStore, error)

// BlobStoreRegistry maps storage driver names ("fs", "s3") to factories.
type BlobStoreRegistry struct {
	mu        sync.RWMutex
	factories map[string]BlobStoreFactory
}

func NewBlobStoreRegistry() *BlobStoreRegistry {
	return &BlobStoreRegistry{factories: make(map[string]BlobStoreFactory)}
}

func (r *BlobStoreRegistry) MustRegister(driver string, factory BlobStoreFactory) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.factories[driver]; exists {
		panic(fmt.Sprintf("blob store driver %q already registered", driver))
	}
	r.factories[driver] = factory
}

func (r *BlobStoreRegistry) Build(ctx context.Context, driver string, config json.RawMessage) (BlobStore, error) {
	r.mu.RLock()
	factory, ok := r.factories[driver]
	r.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("unknown blob store driver %q", driver)
	}
	return factory(ctx, config)
}
