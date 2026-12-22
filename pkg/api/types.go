package api

import (
	"encoding/json"
	"time"
)

// Shared strongly-typed API contracts (Code-First SSOT).
// Huma v2 derives OpenAPI 3.1 directly from these structs, Console generates TS+Zod from OpenAPI,
// and arkactl imports this package directly.

type ProblemError struct {
	References    []string              `json:"references,omitempty"`
	Type          string                `json:"type"`
	Title         string                `json:"title"`
	Status        int                   `json:"status"`
	Code          string                `json:"code"`
	Detail        string                `json:"detail"`
	RequestID     string                `json:"requestId"`
	Readiness     *ReadinessResponse    `json:"readiness,omitempty"`
	LicensePolicy *LicensePolicyProblem `json:"licensePolicy,omitempty"`
}

type HealthResponse struct {
	Status  string `json:"status" example:"ok"`
	Version string `json:"version" example:"0.1.0"`
}

type OverviewStats struct {
	Scoped       bool  `json:"scoped,omitempty" doc:"Counts cover readable online repositories, visible files and the distinct versions and blobs they reference"`
	Repositories int64 `json:"repositories"`
	Artifacts    int64 `json:"artifacts"`
	Assets       int64 `json:"assets"`
	UniqueBlobs  int64 `json:"uniqueBlobs"`
	TotalBytes   int64 `json:"totalBytes"`
}

type FormatCapabilities struct {
	HostedHTMLReports     bool `json:"hostedHTMLReports,omitempty"`
	RetentionRecovery     bool `json:"retentionRecovery,omitempty"`
	Hosted                bool `json:"hosted"`
	Proxy                 bool `json:"proxy"`
	Group                 bool `json:"group"`
	NexusPathCompat       bool `json:"nexusPathCompat"`
	HostedDirectoryDelete bool `json:"hostedDirectoryDelete"`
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
	ID              string                  `json:"id"`
	Name            string                  `json:"name"`
	Driver          string                  `json:"driver"`
	IsDefault       bool                    `json:"isDefault"`
	Config          StoragePoolConfigView   `json:"config"`
	Capabilities    StoragePoolCapabilities `json:"capabilities" doc:"Features supported by the configured backend and authentication mode. Credentials must have the permissions required by each operation."`
	RepositoryCount int64                   `json:"repositoryCount"`
	BlobCount       int64                   `json:"blobCount"`
	TotalBytes      int64                   `json:"totalBytes"`
	CreatedAt       time.Time               `json:"createdAt"`
	UpdatedAt       time.Time               `json:"updatedAt"`
}

type StoragePoolCapabilities struct {
	UploadStaging     bool `json:"uploadStaging" doc:"The backend can store resumable upload parts. Filesystem pools require a shared mount for multiple replicas."`
	GenerationCleanup bool `json:"generationCleanup" doc:"The backend can enumerate ordinary blob generations for orphan cleanup."`
	PresignedDownload bool `json:"presignedDownload" doc:"The backend can sign direct downloads when allowed by server policy."`
}

type StoragePoolList struct {
	Items []StoragePool `json:"items"`
	Total int           `json:"total"`
}

type UpstreamConfigInput struct {
	StreamingDownloadEnabled *bool   `json:"streamingDownloadEnabled,omitempty" doc:"Enable progressive Raw and OCI blob proxy cache misses. Omit on update to keep the current setting. Scan gates and release age require buffering."`
	ProxyURL                 *string `json:"proxyUrl,omitempty" doc:"Outbound proxy URL without inline credentials. Set to an empty string to disable it."`
	ProxyUsername            *string `json:"proxyUsername,omitempty"`
	ProxyPassword            string  `json:"proxyPassword,omitempty" writeOnly:"true"`
	ClearProxyAuth           bool    `json:"clearProxyAuth,omitempty" doc:"Remove stored outbound proxy authentication credentials."`
	URL                      string  `json:"url,omitempty" format:"uri" doc:"Upstream base URL. Required when setting origin options. Omit when patching only outbound proxy settings."`
	Username                 string  `json:"username,omitempty"`
	Password                 string  `json:"password,omitempty"`
	BearerToken              string  `json:"bearerToken,omitempty"`
	CacheTTLSeconds          int     `json:"cacheTtlSeconds,omitempty" minimum:"0" doc:"Cache TTL in seconds for immutable release artifacts (default 3600)"`
	MetadataCacheTTLSec      int     `json:"metadataCacheTtlSeconds,omitempty" minimum:"0" doc:"Cache TTL in seconds for mutable index/metadata files (default 300)"`
	NegativeCacheTTLSec      int     `json:"negativeCacheTtlSeconds,omitempty" minimum:"0" doc:"Negative cache TTL in seconds for upstream 404 responses (0 disables)"`
	PullThroughPersist       bool    `json:"pullThroughPersist,omitempty" doc:"Persist proxied upstream assets locally for zero-downtime migration"`
}

// UpstreamConfigView never returns plaintext passwords or tokens.
type UpstreamConfigView struct {
	StreamingDownloadEnabled bool   `json:"streamingDownloadEnabled" doc:"Whether progressive proxy downloads are enabled for this repository"`
	ProxyURL                 string `json:"proxyUrl,omitempty"`
	ProxyUsername            string `json:"proxyUsername,omitempty"`
	HasProxyPassword         bool   `json:"hasProxyPassword"`
	URL                      string `json:"url"`
	Username                 string `json:"username,omitempty"`
	HasPassword              bool   `json:"hasPassword"`
	HasBearerToken           bool   `json:"hasBearerToken"`
	CacheTTLSeconds          int    `json:"cacheTtlSeconds"`
	MetadataCacheTTLSec      int    `json:"metadataCacheTtlSeconds"`
	NegativeCacheTTLSec      int    `json:"negativeCacheTtlSeconds"`
	PullThroughPersist       bool   `json:"pullThroughPersist"`
}

type ObservabilityStatus struct {
	MetricsEnabled         bool   `json:"metricsEnabled"`
	MetricsPath            string `json:"metricsPath" doc:"Scrape path on the selected listener, or empty when disabled"`
	MetricsMode            string `json:"metricsMode" enum:"disabled,main,dedicated" doc:"Listener serving Prometheus metrics"`
	MetricsAuthMode        string `json:"metricsAuthMode" enum:"none,bearer,bearer_or_admin" doc:"Scrape authentication: public, static bearer token, or static token or platform administrator"`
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
	UsageRestricted   bool                `json:"usageRestricted,omitempty" doc:"Repository-wide totals are withheld. Zero counters must not be interpreted as an empty repository."`
	AllowedActions    []string            `json:"allowedActions,omitempty"`
	RoutingRuleID     string              `json:"routingRuleId,omitempty" doc:"Routing rule UUID. An empty string removes a binding."`
	ProxyPolicy       *ProxyPolicy        `json:"proxyPolicy,omitempty"`
	WritePolicy       string              `json:"writePolicy" enum:"allow,allow_once,deny" doc:"Hosted repository write policy (default allow)"`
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

	FormatConfig *RepositoryFormatConfig `json:"formatConfig,omitempty"`
}

type RepositoryList struct {
	Items []Repository `json:"items"`
	Total int          `json:"total"`
}

type CreateRepositoryRequest struct {
	RoutingRuleID    string               `json:"routingRuleId,omitempty" doc:"Routing rule UUID. An empty string removes a binding."`
	ProxyPolicy      *ProxyPolicy         `json:"proxyPolicy,omitempty"`
	WritePolicy      string               `json:"writePolicy,omitempty" enum:"allow,allow_once,deny" doc:"Hosted repository write policy (default allow)"`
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

	FormatConfig *RepositoryFormatConfig `json:"formatConfig,omitempty"`
}

type UpdateRepositoryRequest struct {
	RoutingRuleID    *string              `json:"routingRuleId,omitempty" doc:"Routing rule UUID. An empty string removes a binding."`
	ProxyPolicy      *ProxyPolicyPatch    `json:"proxyPolicy,omitempty"`
	WritePolicy      *string              `json:"writePolicy,omitempty" enum:"allow,allow_once,deny" doc:"Hosted repository write policy (default allow)"`
	Description      *string              `json:"description,omitempty" maxLength:"512"`
	AnonymousRead    *bool                `json:"anonymousRead,omitempty"`
	Online           *bool                `json:"online,omitempty"`
	QuotaBytes       *int64               `json:"quotaBytes,omitempty" minimum:"0"`
	QuotaWarnPercent *int                 `json:"quotaWarnPercent,omitempty" minimum:"0" maximum:"100"`
	Upstream         *UpstreamConfigInput `json:"upstream,omitempty"`
	MemberIDs        []string             `json:"memberIds,omitempty"`

	FormatConfig *RepositoryFormatConfig `json:"formatConfig,omitempty" doc:"Patch the supplied format configuration fields"`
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
	Role             string     `json:"role,omitempty" enum:"primary,variant,metadata,index,evidence,internal"`
	ID               string     `json:"id"`
	RepoID           string     `json:"repoId"`
	ArtifactID       *string    `json:"artifactId,omitempty"`
	Path             string     `json:"path"`
	DownloadURL      string     `json:"downloadUrl"`
	ContentType      string     `json:"contentType"`
	SizeBytes        int64      `json:"sizeBytes"`
	SHA256           string     `json:"sha256"`
	SHA1             string     `json:"sha1"`
	MD5              string     `json:"md5"`
	SHA512           string     `json:"sha512"`
	Uploader         string     `json:"uploader"`
	UploaderIP       string     `json:"uploaderIp"`
	Origin           string     `json:"origin"`
	DownloadCount    int64      `json:"downloadCount"`
	LastDownloadedAt *time.Time `json:"lastDownloadedAt,omitempty"`
	UpstreamETag     string     `json:"upstreamEtag,omitempty"`
	CachedAt         *time.Time `json:"cachedAt,omitempty"`
	CreatedAt        time.Time  `json:"createdAt"`
	UpdatedAt        time.Time  `json:"updatedAt"`
}

type AssetDetailInput struct {
	ID   string `path:"id" format:"uuid"`
	Path string `query:"path" required:"true" minLength:"1" doc:"Exact stored asset path relative to the repository"`
}

type AssetSecuritySummary struct {
	LatestScanStatus   string                  `json:"latestScanStatus"`
	CriticalCount      int                     `json:"criticalCount"`
	HighCount          int                     `json:"highCount"`
	MediumCount        int                     `json:"mediumCount"`
	LowCount           int                     `json:"lowCount"`
	SBOMCount          int                     `json:"sbomCount"`
	VerifiedSignatures int                     `json:"verifiedSignatures"`
	Quarantined        bool                    `json:"quarantined"`
	QuarantineReason   string                  `json:"quarantineReason"`
	License            *AssetLicenseAssessment `json:"license,omitempty"`
}

type AssetDetailResponse struct {
	Aliases         []string              `json:"aliases,omitempty" doc:"Readable aliases currently pointing to the selected version"`
	Withdrawn       *bool                 `json:"withdrawn,omitempty" doc:"Withdrawal status, only when confirmed by matching registry metadata"`
	RequiredSDK     string                `json:"requiredSdk,omitempty"`
	DependencyNames []string              `json:"dependencyNames,omitempty"`
	Asset           Asset                 `json:"asset"`
	RepoName        string                `json:"repoName"`
	Format          string                `json:"format"`
	RepoType        string                `json:"repoType"`
	Filename        string                `json:"filename"`
	DownloadPath    string                `json:"downloadPath"`
	Artifact        *Artifact             `json:"artifact,omitempty"`
	UsageSnippets   []ClientSnippet       `json:"usageSnippets"`
	SiblingAssets   []Asset               `json:"siblingAssets"`
	Security        *AssetSecuritySummary `json:"security"`
}

type AssetList struct {
	Items               []Asset                  `json:"items"`
	Total               int64                    `json:"total"`
	Evidence            *AssetEvidenceStatusList `json:"evidence,omitempty"`
	EvidenceUnavailable bool                     `json:"evidenceUnavailable,omitempty" doc:"The requested evidence lookup failed. The asset page is still available"`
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

type UpdateUserRequest struct {
	DisplayName *string `json:"displayName,omitempty" maxLength:"128"`
	Email       *string `json:"email,omitempty" maxLength:"256"`
	Role        *string `json:"role,omitempty" enum:"admin,member"`
	Disabled    *bool   `json:"disabled,omitempty"`
	Password    *string `json:"password,omitempty" minLength:"8" writeOnly:"true"`
}

type ChangePasswordRequest struct {
	CurrentPassword string `json:"currentPassword" required:"true" minLength:"1" writeOnly:"true"`
	NewPassword     string `json:"newPassword" required:"true" minLength:"8" writeOnly:"true"`
}

type LoginResponse struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expiresAt"`
	User      User      `json:"user"`
}

type CurrentPrincipal struct {
	Capabilities  []string `json:"capabilities"`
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
	Scopes      []string   `json:"scopes" doc:"Stored token scopes. An empty list inherits the owner's permissions. Native publication tokens store their repository ID here."`
	ExpiresAt   *time.Time `json:"expiresAt,omitempty"`
	LastUsedAt  *time.Time `json:"lastUsedAt,omitempty"`
	RevokedAt   *time.Time `json:"revokedAt,omitempty"`
	CreatedAt   time.Time  `json:"createdAt"`
}

type CreateAPITokenRequest struct {
	Name          string   `json:"name" required:"true" minLength:"1" maxLength:"64"`
	Scopes        []string `json:"scopes,omitempty" enum:"read,write,admin" doc:"Optional permission ceiling. The highest scope applies: read permits reads, write also permits artifact mutations, and admin also permits management operations. The owner must still be authorized. Omit or use an empty list to inherit all owner permissions. Scoped tokens cannot manage credentials or exchange for an unscoped protocol session."`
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
	SelectorID string    `json:"selectorId,omitempty" format:"uuid"`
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
	SelectorID string `json:"selectorId,omitempty" format:"uuid"`
	UserID     string `json:"userId,omitempty" format:"uuid"`
	TeamID     string `json:"teamId,omitempty" format:"uuid"`
	PathPrefix string `json:"pathPrefix,omitempty"`
	Permission string `json:"permission" required:"true" enum:"read,write,admin"`
}

type MigrationSource struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	Driver         string    `json:"driver" enum:"nexus3,arka,artifactory,harbor"`
	BaseURL        string    `json:"baseUrl"`
	Username       string    `json:"username,omitempty"`
	HasPassword    bool      `json:"hasPassword"`
	HasBearerToken bool      `json:"hasBearerToken"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

type MigrationDriver struct {
	Driver      string `json:"driver"`
	DisplayName string `json:"displayName"`
}

type MigrationDriverList struct {
	Items []MigrationDriver `json:"items"`
	Total int               `json:"total"`
}

type MigrationSourceList struct {
	Items []MigrationSource `json:"items"`
	Total int               `json:"total"`
}

type CreateMigrationSourceRequest struct {
	Name        string `json:"name" required:"true" minLength:"1" maxLength:"64"`
	Driver      string `json:"driver,omitempty" default:"nexus3" enum:"nexus3,arka,artifactory,harbor"`
	BaseURL     string `json:"baseUrl" required:"true" format:"uri"`
	Username    string `json:"username,omitempty"`
	Password    string `json:"password,omitempty" doc:"Source password, or Artifactory API key when username is omitted"`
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
	Public      *bool  `json:"public,omitempty" doc:"Whether the source repository allows anonymous reads, when reported"`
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
	SourceID       string     `json:"sourceId" required:"true"`
	SourceRepoName string     `json:"sourceRepoName" required:"true" minLength:"1"`
	TargetRepoID   string     `json:"targetRepoId" required:"true"`
	DryRun         bool       `json:"dryRun,omitempty"`
	Cutover        bool       `json:"cutover,omitempty" doc:"Reconcile Nexus governance and persist an incremental cutover checkpoint"`
	Since          *time.Time `json:"since,omitempty" doc:"Inclusive source timestamp for an incremental Artifactory or Harbor import"`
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

type AuditExportResponse struct {
	Format      string `json:"format" enum:"csv,json"`
	Filename    string `json:"filename"`
	ContentType string `json:"contentType"`
	Count       int    `json:"count"`
	Content     string `json:"content"`
}
