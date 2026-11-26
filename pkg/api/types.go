package api

import (
	"encoding/json"
	"time"
)

// Shared strongly-typed API contracts (Code-First SSOT).
// Huma v2 derives OpenAPI 3.1 directly from these structs, Console generates TS+Zod from OpenAPI,
// and arkactl imports this package directly.

type ProblemError struct {
	Type      string             `json:"type"`
	Title     string             `json:"title"`
	Status    int                `json:"status"`
	Code      string             `json:"code"`
	Detail    string             `json:"detail"`
	RequestID string             `json:"requestId"`
	Readiness *ReadinessResponse `json:"readiness,omitempty"`
}

type HealthResponse struct {
	Status  string `json:"status" example:"ok"`
	Version string `json:"version" example:"0.1.0"`
}

type OverviewStats struct {
	Repositories int64 `json:"repositories"`
	Artifacts    int64 `json:"artifacts"`
	Assets       int64 `json:"assets"`
	UniqueBlobs  int64 `json:"uniqueBlobs"`
	TotalBytes   int64 `json:"totalBytes"`
}

type FormatCapabilities struct {
	Hosted          bool `json:"hosted"`
	Proxy           bool `json:"proxy"`
	Group           bool `json:"group"`
	NexusPathCompat bool `json:"nexusPathCompat"`
}

type FormatDescriptor struct {
	Name         string             `json:"name"`
	DisplayName  string             `json:"displayName"`
	Description  string             `json:"description"`
	Capabilities FormatCapabilities `json:"capabilities"`
}

type FormatList struct {
	Items []FormatDescriptor `json:"items"`
	Total int                `json:"total"`
}

type StoragePool struct {
	ID              string                `json:"id"`
	Name            string                `json:"name"`
	Driver          string                `json:"driver"`
	IsDefault       bool                  `json:"isDefault"`
	Config          StoragePoolConfigView `json:"config"`
	RepositoryCount int64                 `json:"repositoryCount"`
	BlobCount       int64                 `json:"blobCount"`
	TotalBytes      int64                 `json:"totalBytes"`
	CreatedAt       time.Time             `json:"createdAt"`
	UpdatedAt       time.Time             `json:"updatedAt"`
}

type StoragePoolList struct {
	Items []StoragePool `json:"items"`
	Total int           `json:"total"`
}

type UpstreamConfigInput struct {
	URL                 string `json:"url" required:"true" format:"uri" doc:"Upstream base URL (e.g. https://repo1.maven.org/maven2 or https://nexus.internal/repository/maven-releases)"`
	Username            string `json:"username,omitempty"`
	Password            string `json:"password,omitempty"`
	BearerToken         string `json:"bearerToken,omitempty"`
	CacheTTLSeconds     int    `json:"cacheTtlSeconds,omitempty" minimum:"0" doc:"Cache TTL in seconds for immutable release artifacts (default 3600)"`
	MetadataCacheTTLSec int    `json:"metadataCacheTtlSeconds,omitempty" minimum:"0" doc:"Cache TTL in seconds for mutable index/metadata files (default 300)"`
	NegativeCacheTTLSec int    `json:"negativeCacheTtlSeconds,omitempty" minimum:"0" doc:"Negative cache TTL in seconds for upstream 404 responses (0 disables)"`
	PullThroughPersist  bool   `json:"pullThroughPersist,omitempty" doc:"Persist proxied upstream assets locally for zero-downtime migration"`
}

// UpstreamConfigView never returns plaintext passwords or tokens.
type UpstreamConfigView struct {
	URL                 string `json:"url"`
	Username            string `json:"username,omitempty"`
	HasPassword         bool   `json:"hasPassword"`
	HasBearerToken      bool   `json:"hasBearerToken"`
	CacheTTLSeconds     int    `json:"cacheTtlSeconds"`
	MetadataCacheTTLSec int    `json:"metadataCacheTtlSeconds"`
	NegativeCacheTTLSec int    `json:"negativeCacheTtlSeconds"`
	PullThroughPersist  bool   `json:"pullThroughPersist"`
}

type ObservabilityStatus struct {
	MetricsEnabled         bool   `json:"metricsEnabled"`
	MetricsPath            string `json:"metricsPath"`
	TracingEnabled         bool   `json:"tracingEnabled"`
	PresignRedirectEnabled bool   `json:"presignRedirectEnabled"`
	PresignTTLSeconds      int64  `json:"presignTtlSeconds"`
	PresignMinBytes        int64  `json:"presignMinBytes"`
	HTTPRequestsTotal      uint64 `json:"httpRequestsTotal"`
	ProxyCacheHits         uint64 `json:"proxyCacheHits"`
	ProxyCacheMisses       uint64 `json:"proxyCacheMisses"`
	ProxyRevalidated       uint64 `json:"proxyRevalidated"`
	ProxyNegativeHits      uint64 `json:"proxyNegativeHits"`
	PresignRedirects       uint64 `json:"presignRedirects"`
	RangeRequests          uint64 `json:"rangeRequests"`
	NotModifiedCount       uint64 `json:"notModifiedCount"`
	BlobStoreErrors        uint64 `json:"blobStoreErrors"`
	GCReclaimedBytes       uint64 `json:"gcReclaimedBytes"`
	GCDeletedBlobs         uint64 `json:"gcDeletedBlobs"`
}

type Repository struct {
	ID                string              `json:"id"`
	Name              string              `json:"name"`
	Format            string              `json:"format"`
	Type              string              `json:"type" enum:"hosted,proxy,group"`
	PoolID            string              `json:"poolId"`
	Description       string              `json:"description"`
	AnonymousRead     bool                `json:"anonymousRead"`
	Online            bool                `json:"online"`
	QuotaBytes        int64               `json:"quotaBytes" doc:"Hard capacity quota in bytes (0 = unlimited)"`
	QuotaWarnPercent  int                 `json:"quotaWarnPercent" doc:"Soft warning threshold percentage (0-100)"`
	QuotaStatus       string              `json:"quotaStatus" enum:"unlimited,ok,warning,exceeded"`
	QuotaUsagePercent float64             `json:"quotaUsagePercent"`
	EndpointURL       string              `json:"endpointUrl" doc:"Nexus-compatible repository base URL (/repository/{name}/)"`
	Upstream          *UpstreamConfigView `json:"upstream,omitempty"`
	MemberIDs         []string            `json:"memberIds"`
	AssetCount        int64               `json:"assetCount"`
	TotalBytes        int64               `json:"totalBytes"`
	CreatedAt         time.Time           `json:"createdAt"`
	UpdatedAt         time.Time           `json:"updatedAt"`
}

type RepositoryList struct {
	Items []Repository `json:"items"`
	Total int          `json:"total"`
}

type CreateRepositoryRequest struct {
	Name             string               `json:"name" required:"true" minLength:"1" maxLength:"64" pattern:"^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$"`
	Format           string               `json:"format" required:"true" minLength:"1"`
	Type             string               `json:"type" required:"true" enum:"hosted,proxy,group"`
	PoolID           string               `json:"poolId,omitempty"`
	Description      string               `json:"description,omitempty" maxLength:"512"`
	AnonymousRead    bool                 `json:"anonymousRead,omitempty"`
	QuotaBytes       int64                `json:"quotaBytes,omitempty" minimum:"0" doc:"Hard capacity quota in bytes (0 = unlimited)"`
	QuotaWarnPercent int                  `json:"quotaWarnPercent,omitempty" minimum:"0" maximum:"100" doc:"Soft warning percentage (default 80)"`
	Upstream         *UpstreamConfigInput `json:"upstream,omitempty"`
	MemberIDs        []string             `json:"memberIds,omitempty"`
}

type UpdateRepositoryRequest struct {
	Description      *string              `json:"description,omitempty" maxLength:"512"`
	AnonymousRead    *bool                `json:"anonymousRead,omitempty"`
	Online           *bool                `json:"online,omitempty"`
	QuotaBytes       *int64               `json:"quotaBytes,omitempty" minimum:"0"`
	QuotaWarnPercent *int                 `json:"quotaWarnPercent,omitempty" minimum:"0" maximum:"100"`
	Upstream         *UpstreamConfigInput `json:"upstream,omitempty"`
	MemberIDs        []string             `json:"memberIds,omitempty"`
}

type ClientSnippet struct {
	Title       string `json:"title"`
	Language    string `json:"language"`
	Description string `json:"description"`
	Content     string `json:"content"`
}

type ClientSnippetList struct {
	Items []ClientSnippet `json:"items"`
	Total int             `json:"total"`
}

type Artifact struct {
	ID         string          `json:"id"`
	RepoID     string          `json:"repoId"`
	Namespace  string          `json:"namespace"`
	Name       string          `json:"name"`
	Version    string          `json:"version"`
	Attributes json.RawMessage `json:"attributes,omitempty"`
	CreatedAt  time.Time       `json:"createdAt"`
	UpdatedAt  time.Time       `json:"updatedAt"`
}

type ArtifactList struct {
	Items []Artifact `json:"items"`
	Total int64      `json:"total"`
}

type Asset struct {
	ID           string     `json:"id"`
	RepoID       string     `json:"repoId"`
	ArtifactID   *string    `json:"artifactId,omitempty"`
	Path         string     `json:"path"`
	DownloadURL  string     `json:"downloadUrl"`
	ContentType  string     `json:"contentType"`
	SizeBytes    int64      `json:"sizeBytes"`
	SHA256       string     `json:"sha256"`
	SHA1         string     `json:"sha1"`
	MD5          string     `json:"md5"`
	UpstreamETag string     `json:"upstreamEtag,omitempty"`
	CachedAt     *time.Time `json:"cachedAt,omitempty"`
	CreatedAt    time.Time  `json:"createdAt"`
	UpdatedAt    time.Time  `json:"updatedAt"`
}

type AssetList struct {
	Items []Asset `json:"items"`
	Total int64   `json:"total"`
}

type LoginRequest struct {
	Username string `json:"username" required:"true" minLength:"1"`
	Password string `json:"password" required:"true" minLength:"1"`
}

type User struct {
	ID          string    `json:"id"`
	Username    string    `json:"username"`
	DisplayName string    `json:"displayName"`
	Email       string    `json:"email"`
	Role        string    `json:"role" enum:"admin,member"`
	Disabled    bool      `json:"disabled"`
	CreatedAt   time.Time `json:"createdAt"`
}

type UserList struct {
	Items []User `json:"items"`
	Total int    `json:"total"`
}

type CreateUserRequest struct {
	Username    string `json:"username" required:"true" minLength:"2" maxLength:"64"`
	DisplayName string `json:"displayName,omitempty" maxLength:"128"`
	Email       string `json:"email,omitempty" maxLength:"256"`
	Role        string `json:"role" required:"true" enum:"admin,member"`
	Password    string `json:"password" required:"true" minLength:"8"`
}

type LoginResponse struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expiresAt"`
	User      User      `json:"user"`
}

type CurrentPrincipal struct {
	Authenticated bool     `json:"authenticated"`
	UserID        string   `json:"userId,omitempty"`
	Username      string   `json:"username"`
	Role          string   `json:"role"`
	AuthMethod    string   `json:"authMethod"`
	Teams         []string `json:"teams"`
}

type APIToken struct {
	ID          string     `json:"id"`
	UserID      string     `json:"userId"`
	Name        string     `json:"name"`
	TokenPrefix string     `json:"tokenPrefix"`
	Scopes      []string   `json:"scopes"`
	ExpiresAt   *time.Time `json:"expiresAt,omitempty"`
	LastUsedAt  *time.Time `json:"lastUsedAt,omitempty"`
	RevokedAt   *time.Time `json:"revokedAt,omitempty"`
	CreatedAt   time.Time  `json:"createdAt"`
}

type CreateAPITokenRequest struct {
	Name          string   `json:"name" required:"true" minLength:"1" maxLength:"64"`
	Scopes        []string `json:"scopes,omitempty"`
	ExpiresInDays int      `json:"expiresInDays,omitempty" minimum:"0" maximum:"3650"`
}

type CreateAPITokenResponse struct {
	Token     APIToken `json:"token"`
	Plaintext string   `json:"plaintext" doc:"Returned once on creation; store securely"`
}

type APITokenList struct {
	Items []APIToken `json:"items"`
	Total int        `json:"total"`
}

type Grant struct {
	ID         string    `json:"id"`
	UserID     string    `json:"userId,omitempty"`
	TeamID     string    `json:"teamId,omitempty"`
	PathPrefix string    `json:"pathPrefix,omitempty"`
	RepoID     string    `json:"repoId"`
	Permission string    `json:"permission" enum:"read,write,admin"`
	CreatedAt  time.Time `json:"createdAt"`
}

type GrantList struct {
	Items []Grant `json:"items"`
	Total int     `json:"total"`
}

type UpsertGrantRequest struct {
	UserID     string `json:"userId,omitempty" format:"uuid"`
	TeamID     string `json:"teamId,omitempty" format:"uuid"`
	PathPrefix string `json:"pathPrefix,omitempty"`
	Permission string `json:"permission" required:"true" enum:"read,write,admin"`
}

type MigrationSource struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	Driver         string    `json:"driver" enum:"nexus3"`
	BaseURL        string    `json:"baseUrl"`
	Username       string    `json:"username,omitempty"`
	HasPassword    bool      `json:"hasPassword"`
	HasBearerToken bool      `json:"hasBearerToken"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

type MigrationSourceList struct {
	Items []MigrationSource `json:"items"`
	Total int               `json:"total"`
}

type CreateMigrationSourceRequest struct {
	Name        string `json:"name" required:"true" minLength:"1" maxLength:"64"`
	Driver      string `json:"driver" required:"true" enum:"nexus3"`
	BaseURL     string `json:"baseUrl" required:"true" format:"uri"`
	Username    string `json:"username,omitempty"`
	Password    string `json:"password,omitempty"`
	BearerToken string `json:"bearerToken,omitempty"`
}

type MigrationTestResponse struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

type RemoteRepository struct {
	Name        string `json:"name"`
	Format      string `json:"format"`
	RawFormat   string `json:"rawFormat"`
	Type        string `json:"type"`
	URL         string `json:"url"`
	Online      bool   `json:"online"`
	Supported   bool   `json:"supported"`
	Unsupported string `json:"unsupported,omitempty"`
}

type RemoteRepositoryList struct {
	Items []RemoteRepository `json:"items"`
	Total int                `json:"total"`
}

type MigrationJob struct {
	ID               string     `json:"id"`
	SourceID         string     `json:"sourceId"`
	SourceRepoName   string     `json:"sourceRepoName"`
	TargetRepoID     string     `json:"targetRepoId"`
	Status           string     `json:"status" enum:"pending,running,completed,failed,canceled"`
	DryRun           bool       `json:"dryRun"`
	TotalDiscovered  int64      `json:"totalDiscovered"`
	ImportedCount    int64      `json:"importedCount"`
	SkippedCount     int64      `json:"skippedCount"`
	FailedCount      int64      `json:"failedCount"`
	BytesTransferred int64      `json:"bytesTransferred"`
	LastError        string     `json:"lastError,omitempty"`
	StartedAt        *time.Time `json:"startedAt,omitempty"`
	CompletedAt      *time.Time `json:"completedAt,omitempty"`
	CreatedAt        time.Time  `json:"createdAt"`
	UpdatedAt        time.Time  `json:"updatedAt"`
}

type MigrationJobList struct {
	Items []MigrationJob `json:"items"`
	Total int            `json:"total"`
}

type StartMigrationJobRequest struct {
	SourceID       string `json:"sourceId" required:"true"`
	SourceRepoName string `json:"sourceRepoName" required:"true" minLength:"1"`
	TargetRepoID   string `json:"targetRepoId" required:"true"`
	DryRun         bool   `json:"dryRun,omitempty"`
}

type AuditEvent struct {
	ID           string          `json:"id"`
	Actor        string          `json:"actor"`
	Action       string          `json:"action"`
	ResourceType string          `json:"resourceType"`
	ResourceID   string          `json:"resourceId"`
	Outcome      string          `json:"outcome"`
	Detail       json.RawMessage `json:"detail,omitempty"`
	RequestID    string          `json:"requestId"`
	CreatedAt    time.Time       `json:"createdAt"`
}

type AuditEventList struct {
	Items []AuditEvent `json:"items"`
	Total int64        `json:"total"`
}
