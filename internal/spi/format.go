package spi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"sync"

	"github.com/ccsert/arka/internal/domain"
)

// FormatCapabilities declares what repository types and features a format driver supports.
type FormatCapabilities struct {
	HostedHTMLReports     bool
	RetentionRecovery     bool
	Hosted                bool
	Proxy                 bool
	Group                 bool
	NexusPathCompat       bool
	HostedDirectoryDelete bool
}

// FormatDescriptor is static metadata exposed via /api/v1/formats so CLI & Console
// discover capabilities dynamically without hardcoding format switches.
type FormatDescriptor struct {
	Name         string
	DisplayName  string
	Description  string
	Capabilities FormatCapabilities
}

// ClientSnippet is a ready-to-paste client configuration example (e.g. Maven settings.xml, curl).
type ClientSnippet struct {
	Title       string
	Language    string
	Description string
	Content     string
}

// AssetUsageProvider generates per-artifact install or download snippets.
type AssetUsageProvider interface {
	AssetUsageSnippets(baseURL string, repo domain.Repository, asset domain.Asset, artifact *domain.Artifact) []ClientSnippet
}

// AssetDownloadPathProvider maps a stored key to its native protocol route.
type AssetDownloadPathProvider interface {
	AssetDownloadPath(repo domain.Repository, asset domain.Asset, artifact *domain.Artifact) string
}

// Coordinate is the optional logical artifact identity extracted from an asset path.
type Coordinate struct {
	// CatalogNamespace disambiguates stored components without changing authorization scopes.
	CatalogNamespace  string
	VariantAttributes json.RawMessage
	RoleOverride      AssetRole
	Namespace         string
	Name              string
	Version           string
	Attributes        json.RawMessage
}

// ProtocolRequest holds normalized context for a data-plane /repository/{repo}/{relPath} call.
type ProtocolRequest struct {
	Repository domain.Repository
	RelPath    string
	Principal  domain.Principal
	BaseURL    string
}

// Runtime is the narrow capability surface exposed by the micro-kernel to FormatDrivers.
// Formats never touch PostgreSQL or concrete storage drivers directly.
type Runtime interface {
	PutAsset(ctx context.Context, req PutAssetRequest) (domain.Asset, error)
	GetAsset(ctx context.Context, repo domain.Repository, relPath string) (domain.Asset, io.ReadCloser, error)
	HeadAsset(ctx context.Context, repo domain.Repository, relPath string) (domain.Asset, error)
	DeleteAsset(ctx context.Context, repo domain.Repository, relPath string) error
	ListAssets(ctx context.Context, repoID domain.RepoID, prefix string, limit int) ([]domain.Asset, error)
	ResolveGroupMembers(ctx context.Context, group domain.Repository, principal domain.Principal) ([]domain.Repository, error)
	FetchUpstream(ctx context.Context, repo domain.Repository, relPath string) (*UpstreamResponse, error)
	Authorize(ctx context.Context, principal domain.Principal, repo domain.Repository, perm domain.Permission) error
	PublishEvent(ctx context.Context, ev Event)
}

// PutAssetRequest describes an atomic asset + blob write through the micro-kernel.
type PutAssetRequest struct {
	Repository     domain.Repository
	RelPath        string
	ContentType    string
	Body           io.Reader
	Coordinate     *Coordinate
	ExpectedSHA256 string
	ExpectedSHA1   string
	ExpectedMD5    string
	UpstreamETag   string
	IsProxyCache   bool
}

// UpstreamResponse represents a fetched remote object from a proxy upstream.
type UpstreamResponse struct {
	Header         http.Header
	URL            string
	ExpectedSHA256 string
	StatusCode     int
	ContentType    string
	ContentLength  int64
	ETag           string
	Body           io.ReadCloser
}

// ServeAssetOptions controls HTTP caching, headers, and optional S3/RustFS 302 presigned offloading.
type ServeAssetOptions struct {
	// ExpectedSHA256 binds delivery to the selected content when provided.
	ExpectedSHA256       string
	AllowPresignRedirect bool
	ContentTypeOverride  string
	CacheControl         string
	ExtraHeaders         http.Header
	// AssetHeaders derives protocol-specific headers from the same asset being served.
	AssetHeaders func(http.Header, domain.Asset)
	// RangeError optionally writes a protocol-specific 416 response body.
	RangeError func(http.ResponseWriter)
}

// UpstreamFetchOptions configures conditional upstream proxy requests.
type UpstreamFetchOptions struct {
	// ResourcePath is the requesting asset when an upstream call uses a separate protocol route.
	ResourcePath string
	// Discovery authorizes a read of list metadata at repository scope.
	// Callers must filter advertised resources using their concrete permissions.
	Discovery bool
	Method    string
	Headers   http.Header
	Body      io.Reader
	// Reference resolves an upstream-provided URL against the configured origin.
	Reference   string
	IfNoneMatch string
}

// ProxyCacheOptions controls smart proxy caching behavior (mutable metadata vs immutable artifacts).
type ProxyCacheOptions struct {
	Headers http.Header
	// Fetch resolves protocols that require more than one upstream request.
	Fetch func(context.Context, domain.Repository, string) (*UpstreamResponse, error)
	// Mutable selects the shorter MetadataCacheTTLSec policy (e.g. maven-metadata.xml, npm packuments,
	// PyPI simple HTML, Helm index.yaml, Cargo sparse index) instead of the longer artifact TTL.
	Mutable        bool
	Coordinate     *Coordinate
	ContentType    string
	ExpectedSHA256 string
	// UpstreamPaths overrides the cache key as the upstream URL path, in fallback order.
	UpstreamPaths []string
	// MaxBytes bounds metadata and other protocol payloads with a known size limit.
	MaxBytes int64
	// PreparePayload validates or normalizes a response before it reaches storage.
	// The input reader already enforces MaxBytes when configured.
	PreparePayload func(string, io.Reader) (string, io.Reader, error)
	// InspectCoordinate optionally derives coordinates from a bounded payload.
	InspectCoordinate func([]byte) *Coordinate
}

// AssetServerRuntime is an optional spi.Runtime capability implemented by core.Kernel to serve
// assets with ETag/304, Range/206, optional RustFS/S3 302 presigned redirects, and metrics.
type AssetServerRuntime interface {
	ServeAsset(w http.ResponseWriter, r *http.Request, repo domain.Repository, relPath string, opts ServeAssetOptions) error
}

// ProxyDownloadRuntime may deliver a verified-cache miss progressively for
// an HTTP download explicitly opted in by a format driver.
type ProxyDownloadRuntime interface {
	ServeProxyDownload(http.ResponseWriter, *http.Request, domain.Repository, string, ProxyCacheOptions, ServeAssetOptions) (bool, error)
}

// SmartProxyRuntime is an optional spi.Runtime capability implemented by core.Kernel providing
// singleflight deduplication, negative caching, split metadata/artifact TTL, and ETag revalidation.
type SmartProxyRuntime interface {
	ResolveProxyAsset(ctx context.Context, repo domain.Repository, relPath string, opts ProxyCacheOptions) (domain.Asset, bool, error)
	FetchUpstreamWithOptions(ctx context.Context, repo domain.Repository, relPath string, opts UpstreamFetchOptions) (*UpstreamResponse, error)
}

// ProtocolSessionIssuer lets native clients exchange authenticated credentials for a session.
type ProtocolSessionIssuer interface {
	IssueProtocolSession(ctx context.Context, principal domain.Principal) (string, error)
}

// FormatDriver is the single plugin interface every package ecosystem implements.
type FormatDriver interface {
	Descriptor() FormatDescriptor
	ValidateConfig(raw json.RawMessage) error
	ParsePath(relPath string) (cleanPath string, coord *Coordinate, err error)
	Serve(w http.ResponseWriter, r *http.Request, req ProtocolRequest, rt Runtime)
	ImportAsset(ctx context.Context, rt Runtime, repo domain.Repository, relPath string, contentType string, body io.Reader, expectedSHA256 string) (domain.Asset, error)
	ClientSnippets(baseURL string, repo domain.Repository) []ClientSnippet
}

// FormatRegistry holds all registered FormatDrivers.
type FormatRegistry struct {
	mu      sync.RWMutex
	drivers map[string]FormatDriver
}

func NewFormatRegistry() *FormatRegistry {
	return &FormatRegistry{drivers: make(map[string]FormatDriver)}
}

func (r *FormatRegistry) Register(d FormatDriver) error {
	name := d.Descriptor().Name
	if name == "" {
		return fmt.Errorf("format driver name cannot be empty")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.drivers[name]; exists {
		return fmt.Errorf("format driver %q already registered", name)
	}
	r.drivers[name] = d
	return nil
}

func (r *FormatRegistry) MustRegister(d FormatDriver) {
	if err := r.Register(d); err != nil {
		panic(err)
	}
}

func (r *FormatRegistry) Get(name string) (FormatDriver, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	d, ok := r.drivers[name]
	return d, ok
}

func (r *FormatRegistry) Descriptors() []FormatDescriptor {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]FormatDescriptor, 0, len(r.drivers))
	for _, d := range r.drivers {
		out = append(out, d.Descriptor())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
