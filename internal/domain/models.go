package domain

import (
	"encoding/json"
	"time"
)

// RepoType defines the operational mode of a repository.
type RepoType string

const (
	RepoTypeHosted RepoType = "hosted"
	RepoTypeProxy  RepoType = "proxy"
	RepoTypeGroup  RepoType = "group"
)

func (t RepoType) Valid() bool {
	return t == RepoTypeHosted || t == RepoTypeProxy || t == RepoTypeGroup
}

// Role defines platform-level user roles.
type Role string

const (
	RoleAdmin     Role = "admin"
	RoleMember    Role = "member"
	RoleAnonymous Role = "anonymous"
)

func (r Role) Valid() bool {
	return r == RoleAdmin || r == RoleMember
}

// Permission defines repository-scoped actions.
type Permission string

const (
	PermRead  Permission = "read"
	PermWrite Permission = "write"
	PermAdmin Permission = "admin"
)

func (p Permission) Valid() bool {
	return p == PermRead || p == PermWrite || p == PermAdmin
}

// StoragePool represents a named physical blob storage backend (fs, s3, ...).
type StoragePool struct {
	ID        PoolID
	Name      string
	Driver    string
	Config    json.RawMessage
	IsDefault bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

// UpstreamConfig configures proxy or pull-through migration upstream settings.
// Note: Secrets live only in domain/store and are never serialized directly to HTTP DTOs.
type UpstreamConfig struct {
	StreamingDownloadEnabled bool
	ProxyURL                 string
	ProxyUsername            string
	ProxyPassword            string
	URL                      string
	Username                 string
	Password                 string
	BearerToken              string
	CacheTTLSeconds          int
	MetadataCacheTTLSec      int
	NegativeCacheTTLSec      int
	PullThroughPersist       bool // When true, cached upstream objects are also indexed as durable local assets.
}

// Repository is the core format-agnostic repository entity.
type Repository struct {
	AllowedActions   []string // Per-principal view; never persisted.
	RoutingRuleID    *RoutingRuleID
	ProxyPolicy      ProxyPolicy
	GroupAncestors   []Repository // Ordered entry-to-parent chain on a resolved group member only.
	WritePolicy      WritePolicy
	ID               RepoID
	Name             string
	Format           string
	Type             RepoType
	PoolID           PoolID
	Description      string
	AnonymousRead    bool
	Online           bool
	QuotaBytes       int64 // 0 means unlimited.
	QuotaWarnPercent int   // 0..100 soft warning threshold (default 80).
	Upstream         *UpstreamConfig
	FormatConfig     json.RawMessage
	MemberIDs        []RepoID
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// Blob is a deduplicated, content-addressed binary object stored in a StoragePool.
type Blob struct {
	StorageKey string
	ID         BlobID
	PoolID     PoolID
	SHA256     string
	SHA512     string
	SHA1       string
	MD5        string
	SizeBytes  int64
	CreatedAt  time.Time
}

// ObjectKey returns the physical address, including for records written before generations.
func (b Blob) ObjectKey() string  { return BlobObjectKey(b.StorageKey, b.SHA256) }
func (a Asset) ObjectKey() string { return BlobObjectKey(a.StorageKey, a.SHA256) }

func BlobObjectKey(storageKey, digest string) string {
	if storageKey != "" {
		return storageKey
	}
	return digest
}

// Artifact is a logical package/component version within a Repository.
type Artifact struct {
	ID         ArtifactID
	RepoID     RepoID
	Namespace  string
	Name       string
	Version    string
	Attributes json.RawMessage
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// Asset is a concrete addressable file path inside /repository/{repo}/{path}.
type Asset struct {
	RoleOverride          string
	VariantAttributes     string
	StorageKey            string
	ID                    AssetID
	RepoID                RepoID
	ArtifactID            *ArtifactID
	BlobID                BlobID
	Path                  string
	ContentType           string
	SizeBytes             int64
	SHA256                string
	SHA512                string
	Uploader              string
	UploaderIP            string
	Origin                string
	DownloadCount         int64
	LastDownloadedAt      *time.Time
	SHA1                  string
	MD5                   string
	UpstreamETag          string
	UpstreamSourceURLHash string
	CachedAt              *time.Time
	CreatedAt             time.Time
	UpdatedAt             time.Time
}

// User represents a local or federated identity.
type User struct {
	ID           UserID
	Username     string
	DisplayName  string
	Email        string
	Role         Role
	PasswordHash string // Never exposed in API DTOs.
	Disabled     bool
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// APIToken represents a hashed long-lived credential for CI/CD or CLI access.
type APIToken struct {
	ID                 TokenID
	UserID             UserID
	Name               string
	TokenPrefix        string
	TokenHash          string // Never exposed in API DTOs.
	Scopes             []string
	ExpiresAt          *time.Time
	LastUsedAt         *time.Time
	RevokedAt          *time.Time
	CreatedAt          time.Time
	WorkloadProviderID *WorkloadOIDCProviderID
}

// Grant binds a User to a Repository with a specific Permission.
type Grant struct {
	SelectorID         *SelectorID
	SelectorExpression string
	ID                 GrantID
	UserID             *UserID
	TeamID             *TeamID
	PathPrefix         string
	RepoID             RepoID
	Permission         Permission
	CreatedAt          time.Time
}

// Principal is the authenticated actor attached to a request context.
type Principal struct {
	UserID                 UserID
	Username               string
	Role                   Role
	Authenticated          bool
	Teams                  []string
	AuthMethod             string     // "session", "token", "basic", "anonymous"
	APITokenPermission     Permission // Empty for legacy unscoped tokens and other credentials.
	APITokenID             TokenID    // Authenticated credential identity for live revocation checks.
	WorkloadTokenExpiresAt *time.Time // Set only for a verified workload OIDC credential.
	PublishRepoID          RepoID     // Set only for a native short-lived publication token.
}

const RepositoryPublishTokenPrefix = "arkapub"

func AnonymousPrincipal() Principal {
	return Principal{
		Username:      "anonymous",
		Role:          RoleAnonymous,
		Authenticated: false,
		AuthMethod:    "anonymous",
	}
}

// MigrationSource configures an external registry (e.g. Nexus 3) to import from.
type MigrationSource struct {
	ID          MigrationSourceID
	Name        string
	Driver      string // e.g. "nexus3"
	BaseURL     string
	Username    string
	Password    string // Never exposed in API DTOs.
	BearerToken string // Never exposed in API DTOs.
	Config      json.RawMessage
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// MigrationJobStatus tracks lifecycle of a migration execution.
type MigrationJobStatus string

const (
	MigrationStatusPending   MigrationJobStatus = "pending"
	MigrationStatusRunning   MigrationJobStatus = "running"
	MigrationStatusCompleted MigrationJobStatus = "completed"
	MigrationStatusFailed    MigrationJobStatus = "failed"
	MigrationStatusCanceled  MigrationJobStatus = "canceled"
)

// MigrationJob tracks synchronizing assets from a remote source repository into a local Arka repository.
type MigrationJob struct {
	ID                MigrationJobID
	SourceID          MigrationSourceID
	SourceRepoName    string
	TargetRepoID      RepoID
	Status            MigrationJobStatus
	DryRun            bool
	ContinuationToken string
	TotalDiscovered   int64
	ImportedCount     int64
	SkippedCount      int64
	FailedCount       int64
	BytesTransferred  int64
	LastError         string
	StartedAt         *time.Time
	CompletedAt       *time.Time
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// AuditEvent is an immutable operational record produced via the domain EventBus.
type AuditEvent struct {
	ID           AuditEventID
	Actor        string
	Action       string
	ResourceType string
	ResourceID   string
	Outcome      string // "success" or "failure"
	Detail       json.RawMessage
	RequestID    string
	CreatedAt    time.Time
}

// AuditEventFilter specifies optional server-side filters for querying audit events.
type AuditEventFilter struct {
	Query   string
	Outcome string
	Actor   string
	Action  string
	From    *time.Time
	To      *time.Time
	Limit   int
	Offset  int
}
