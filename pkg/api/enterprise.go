package api

import (
	"encoding/json"
	"time"
)

// --- Enhanced Nexus Migration & Zero-Downtime Cutover DTOs ---

type ProvisionFromSourceRequest struct {
	Mode            string   `json:"mode,omitempty" enum:",hosted,pull_through_proxy,preserve_topology" doc:"hosted (default), pull_through_proxy for cutover, or preserve_topology for hosted, proxy and group reconstruction"`
	RepoNames       []string `json:"repoNames,omitempty" doc:"Optional subset of remote repository names to provision"`
	NamePrefix      string   `json:"namePrefix,omitempty" maxLength:"32"`
	AnonymousRead   bool     `json:"anonymousRead,omitempty"`
	CacheTTLSeconds int      `json:"cacheTtlSeconds,omitempty" minimum:"0"`
	DryRun          bool     `json:"dryRun,omitempty"`
}

type ProvisionedRepository struct {
	SourceRepoName string `json:"sourceRepoName"`
	TargetRepoName string `json:"targetRepoName"`
	Format         string `json:"format"`
	RawFormat      string `json:"rawFormat"`
	RepoType       string `json:"repoType"`
	UpstreamURL    string `json:"upstreamUrl,omitempty"`
	Outcome        string `json:"outcome" enum:"created,planned,skipped_existing,unsupported,failed"`
	RepoID         string `json:"repoId,omitempty"`
	Reason         string `json:"reason,omitempty"`
}

type ProvisionFromSourceResponse struct {
	SourceID    string                  `json:"sourceId"`
	SourceName  string                  `json:"sourceName"`
	Mode        string                  `json:"mode"`
	DryRun      bool                    `json:"dryRun"`
	Created     int                     `json:"created"`
	Planned     int                     `json:"planned"`
	Skipped     int                     `json:"skipped"`
	Unsupported int                     `json:"unsupported"`
	Failed      int                     `json:"failed"`
	Items       []ProvisionedRepository `json:"items"`
}

// --- Webhooks DTOs ---

type Webhook struct {
	RepositoryIDs []string  `json:"repositoryIds" nullable:"false" doc:"Empty matches all repositories"`
	Formats       []string  `json:"formats" nullable:"false" doc:"Empty matches all formats"`
	HeaderNames   []string  `json:"headerNames" nullable:"false" doc:"Sorted custom header names"`
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	URL           string    `json:"url"`
	HasSecret     bool      `json:"hasSecret"`
	Events        []string  `json:"events"`
	Enabled       bool      `json:"enabled"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

type WebhookList struct {
	Items []Webhook `json:"items"`
	Total int       `json:"total"`
}

type CreateWebhookRequest struct {
	RepositoryIDs []string          `json:"repositoryIds,omitempty" doc:"Repository UUIDs to match"`
	Formats       []string          `json:"formats,omitempty" doc:"Package formats to match"`
	Headers       map[string]string `json:"headers,omitempty" doc:"Custom receiver headers stored as credentials"`
	Name          string            `json:"name" required:"true" minLength:"1" maxLength:"64"`
	URL           string            `json:"url" required:"true" format:"uri"`
	Secret        string            `json:"secret,omitempty" maxLength:"256"`
	Events        []string          `json:"events" required:"true" minItems:"1" doc:"Event actions to subscribe to (e.g. '*', 'repository.create', 'migration_job.complete')"`
	Enabled       *bool             `json:"enabled,omitempty"`
}

type UpdateWebhookRequest struct {
	Name          *string            `json:"name,omitempty" minLength:"1" maxLength:"64"`
	URL           *string            `json:"url,omitempty" format:"uri"`
	Events        *[]string          `json:"events,omitempty" minItems:"1"`
	Enabled       *bool              `json:"enabled,omitempty"`
	RepositoryIDs *[]string          `json:"repositoryIds,omitempty" doc:"An empty array clears the repository scope"`
	Formats       *[]string          `json:"formats,omitempty" doc:"An empty array clears the format scope"`
	Secret        *string            `json:"secret,omitempty" maxLength:"256"`
	ClearSecret   bool               `json:"clearSecret,omitempty"`
	Headers       *map[string]string `json:"headers,omitempty" doc:"Replace custom headers. An empty object clears them."`
	ClearHeaders  bool               `json:"clearHeaders,omitempty"`
}

type WebhookEventCatalogEntry struct {
	Action                   string          `json:"action"`
	Category                 string          `json:"category"`
	Description              string          `json:"description"`
	SupportsRepositoryFilter bool            `json:"supportsRepositoryFilter"`
	SupportsFormatFilter     bool            `json:"supportsFormatFilter"`
	ExampleDetail            json.RawMessage `json:"exampleDetail"`
}

type WebhookEventCatalogList struct {
	Items []WebhookEventCatalogEntry `json:"items"`
	Total int                        `json:"total"`
}

type WebhookDelivery struct {
	ID           string          `json:"id"`
	WebhookID    string          `json:"webhookId"`
	EventAction  string          `json:"eventAction"`
	Payload      json.RawMessage `json:"payload"`
	StatusCode   int             `json:"statusCode"`
	Success      bool            `json:"success"`
	ErrorMessage string          `json:"errorMessage,omitempty"`
	DurationMs   int64           `json:"durationMs"`
	CreatedAt    time.Time       `json:"createdAt"`
}

type WebhookDeliveryList struct {
	Items []WebhookDelivery `json:"items"`
	Total int               `json:"total"`
}

// --- Retention & Blob GC DTOs ---

type RetentionRule struct {
	PathPrefix   string `json:"pathPrefix,omitempty" maxLength:"1024"`
	IncludeRegex string `json:"includeRegex,omitempty" maxLength:"1024"`
	MaxAgeDays   int    `json:"maxAgeDays,omitempty" minimum:"0" maximum:"3650"`
	IdleDays     int    `json:"idleDays,omitempty" minimum:"0" maximum:"3650" doc:"Only known last-download times qualify; unsupported for grouped formats"`
	MinSizeBytes int64  `json:"minSizeBytes,omitempty" minimum:"0"`
}

type RetentionPolicy struct {
	FileProtectionSupported bool                  `json:"fileProtectionSupported,omitempty"`
	BuildProtection         string                `json:"buildProtection,omitempty" enum:"off,promoted,all"`
	ProtectedPrefix         string                `json:"protectedPrefix,omitempty"`
	RecoverySupported       bool                  `json:"recoverySupported,omitempty"`
	RecoveryDays            int                   `json:"recoveryDays,omitempty"`
	Schedule                *RetentionSchedule    `json:"schedule,omitempty"`
	Bindings                []RetentionDefinition `json:"bindings,omitempty" doc:"Pinned policy versions in evaluation order"`
	ManualOnly              bool                  `json:"manualOnly,omitempty" doc:"Only administrator-confirmed plans may execute"`
	ScheduleIntervalSeconds int64                 `json:"scheduleIntervalSeconds,omitempty" doc:"Server scheduler interval; omitted if disabled"`
	Rules                   []RetentionRule       `json:"rules,omitempty" doc:"Additional groups; conditions within each group are AND, groups are OR. Global protections win."`
	IncludeRegex            string                `json:"includeRegex,omitempty"`
	ExcludeRegex            string                `json:"excludeRegex,omitempty"`
	MinSizeBytes            int64                 `json:"minSizeBytes,omitempty"`
	ID                      string                `json:"id"`
	RepoID                  string                `json:"repoId"`
	Enabled                 bool                  `json:"enabled"`
	MaxAgeDays              int                   `json:"maxAgeDays"`
	KeepLastVersions        int                   `json:"keepLastVersions" doc:"Number of versions to retain using versionGrouping"`
	VersionGrouping         string                `json:"versionGrouping" enum:"asset,maven_snapshot_build,oci_manifest_digest" doc:"Format-derived unit of retention"`
	PathPrefix              string                `json:"pathPrefix"`
	LastRunAt               *time.Time            `json:"lastRunAt,omitempty"`
	CreatedAt               time.Time             `json:"createdAt"`
	UpdatedAt               time.Time             `json:"updatedAt"`
}

type UpsertRetentionPolicyRequest struct {
	ManualOnly        bool             `json:"manualOnly,omitempty" doc:"Enable confirmed runs without scheduling unattended deletion"`
	ExpectedUpdatedAt *time.Time       `json:"expectedUpdatedAt,omitempty" doc:"Reject a concurrent policy change with 409"`
	Rules             *[]RetentionRule `json:"rules,omitempty" maxItems:"8" doc:"Additional cleanup groups. Send an explicit empty list to remove all additional groups."`
	CreateOnly        bool             `json:"createOnly,omitempty" doc:"Create a new rule; return 409 rather than replacing an existing rule"`
	IncludeRegex      string           `json:"includeRegex,omitempty" doc:"Only consider asset paths matching this Go regular expression"`
	ExcludeRegex      string           `json:"excludeRegex,omitempty" doc:"Protect all asset paths matching this Go regular expression"`
	MinSizeBytes      int64            `json:"minSizeBytes,omitempty" minimum:"0" doc:"Only consider assets at or above this size in bytes"`
	Enabled           bool             `json:"enabled"`
	MaxAgeDays        int              `json:"maxAgeDays" minimum:"0"`
	KeepLastVersions  int              `json:"keepLastVersions" minimum:"0" doc:"Keep the newest N assets, timestamped builds per Maven snapshot version, or unique tagged manifest digests per OCI image"`
	PathPrefix        string           `json:"pathPrefix,omitempty"`
}

type RetentionRunRequest struct {
	PlanID            string                        `json:"planId,omitempty" doc:"Required for execution. Use the ID returned by a saved policy preview"`
	Draft             *UpsertRetentionPolicyRequest `json:"draft,omitempty" doc:"Preview only. Does not change the stored policy or issue an executable plan"`
	ExpectedUpdatedAt *time.Time                    `json:"expectedUpdatedAt,omitempty" doc:"Version expected when previewing the saved policy"`
	DryRun            bool                          `json:"dryRun"`
}

type RetentionCandidate struct {
	Policies   []string `json:"policies,omitempty" doc:"Shared policies selecting this asset"`
	Path       string   `json:"path"`
	RuleGroups []int    `json:"ruleGroups,omitempty" doc:"1-based matching groups, with 1 being the original group"`
	Derived    bool     `json:"derived,omitempty" doc:"Selected by the format driver, rather than matching a group directly"`
}

type RetentionRunResult struct {
	GuardedFiles    int64                     `json:"guardedFiles,omitempty" doc:"Otherwise eligible files spared by a file hold, build reference or protected directory"`
	RepositoryFiles int64                     `json:"repositoryFiles,omitempty" doc:"All files in the shared policy repository snapshot"`
	PlanID          string                    `json:"planId,omitempty" doc:"Opaque, single-use confirmation bound to the administrator, repository and preview"`
	ExpiresAt       *time.Time                `json:"expiresAt,omitempty"`
	CompanionCount  int64                     `json:"companionCount,omitempty" doc:"Companion and internal paths included in the result"`
	Candidates      []RetentionCandidate      `json:"candidates,omitempty"`
	Semantic        *RetentionSemanticSummary `json:"semantic,omitempty"`
	RepoID          string                    `json:"repoId"`
	DryRun          bool                      `json:"dryRun"`
	EvaluatedCount  int64                     `json:"evaluatedCount"`
	DeletedAssets   int64                     `json:"deletedAssets"`
	ReclaimedBytes  int64                     `json:"reclaimedBytes"`
	DeletedPaths    []string                  `json:"deletedPaths"`
}

type RetentionSemanticSummary struct {
	Grouping              string `json:"grouping" enum:"maven_snapshot_build,oci_manifest_digest"`
	RetainedGroups        int64  `json:"retainedGroups"`
	DeletedGroups         int64  `json:"deletedGroups"`
	ProtectedSharedLayers int64  `json:"protectedSharedLayers" doc:"OCI layers referenced by both removed and retained versions"`
}

type BlobGCRequest struct {
	DryRun bool `json:"dryRun"`
	Limit  int  `json:"limit,omitempty" minimum:"0" maximum:"5000"`
}

type BlobGCResult struct {
	DryRun         bool  `json:"dryRun"`
	OrphanedBlobs  int64 `json:"orphanedBlobs"`
	DeletedBlobs   int64 `json:"deletedBlobs"`
	ReclaimedBytes int64 `json:"reclaimedBytes"`
}

// --- OIDC DTOs ---

type OIDCProvider struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	IssuerURL       string    `json:"issuerUrl"`
	ClientID        string    `json:"clientId"`
	HasClientSecret bool      `json:"hasClientSecret"`
	RedirectURL     string    `json:"redirectUrl"`
	Scopes          []string  `json:"scopes"`
	DefaultRole     string    `json:"defaultRole" enum:"admin,member"`
	AdminGroups     []string  `json:"adminGroups"`
	Enabled         bool      `json:"enabled"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

type OIDCProviderList struct {
	Items []OIDCProvider `json:"items"`
	Total int            `json:"total"`
}

type UpsertOIDCProviderRequest struct {
	Name         string   `json:"name" required:"true" minLength:"1" maxLength:"64"`
	IssuerURL    string   `json:"issuerUrl" required:"true" format:"uri"`
	ClientID     string   `json:"clientId" required:"true" minLength:"1"`
	ClientSecret string   `json:"clientSecret,omitempty"`
	RedirectURL  string   `json:"redirectUrl" required:"true" format:"uri"`
	Scopes       []string `json:"scopes,omitempty"`
	DefaultRole  string   `json:"defaultRole,omitempty" enum:",admin,member"`
	AdminGroups  []string `json:"adminGroups,omitempty"`
	Enabled      *bool    `json:"enabled,omitempty"`
}

type OIDCStartLoginResponse struct {
	AuthorizationURL string `json:"authorizationUrl"`
	State            string `json:"state"`
}

type OIDCCallbackRequest struct {
	Code  string `json:"code" required:"true" minLength:"1"`
	State string `json:"state" required:"true" minLength:"1"`
}
