package api

import (
	"encoding/json"
	"time"
)

// --- Readiness & HA Probes ---

type ReadinessCheck struct {
	Name      string `json:"name"`
	Status    string `json:"status" enum:"ok,error"`
	LatencyMs int64  `json:"latencyMs"`
	Message   string `json:"message,omitempty"`
}

type ReadinessResponse struct {
	Status    string           `json:"status" enum:"ready,not_ready"`
	Version   string           `json:"version"`
	ReplicaID string           `json:"replicaId"`
	Checks    []ReadinessCheck `json:"checks"`
}

// --- Multi-Storage-Pool CRUD & Connectivity Test ---

// StoragePoolConfigView exposes non-secret pool configuration safely.
type StoragePoolConfigView struct {
	AuthMode              string `json:"authMode,omitempty" enum:"static,aws_default,shared_key,sas,default_credential,service_account_json,adc,anonymous" doc:"Credential source for object storage pools"`
	RootDir               string `json:"rootDir,omitempty"`
	Endpoint              string `json:"endpoint,omitempty"`
	PublicEndpoint        string `json:"publicEndpoint,omitempty"`
	Region                string `json:"region,omitempty"`
	Bucket                string `json:"bucket,omitempty"`
	PathStyle             bool   `json:"pathStyle,omitempty"`
	AutoCreateBucket      bool   `json:"autoCreateBucket,omitempty"`
	HasAccessKey          bool   `json:"hasAccessKey"`
	HasSecretKey          bool   `json:"hasSecretKey"`
	AccountName           string `json:"accountName,omitempty"`
	Container             string `json:"container,omitempty"`
	Prefix                string `json:"prefix,omitempty"`
	HasAccountKey         bool   `json:"hasAccountKey,omitempty"`
	HasSASToken           bool   `json:"hasSasToken,omitempty"`
	HasServiceAccountJSON bool   `json:"hasServiceAccountJson,omitempty" readOnly:"true"`
	FSAccelEnabled        bool   `json:"fsAccelEnabled,omitempty"`
	FSAccelPrefix         string `json:"fsAccelPrefix,omitempty"`
	FSAccelHeader         string `json:"fsAccelHeader,omitempty" enum:"X-Accel-Redirect,X-Sendfile"`
}

type CreateStoragePoolRequest struct {
	AuthMode           string `json:"authMode,omitempty" enum:"static,aws_default,shared_key,sas,default_credential,service_account_json,adc,anonymous" doc:"Defaults to static for S3, shared_key for Azure Blob, and adc for GCS"`
	Name               string `json:"name" required:"true" minLength:"1" maxLength:"64" pattern:"^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$"`
	Driver             string `json:"driver" required:"true" enum:"fs,s3,azure_blob,gcs"`
	IsDefault          bool   `json:"isDefault,omitempty"`
	RootDir            string `json:"rootDir,omitempty" doc:"Filesystem root directory (when driver=fs)"`
	Endpoint           string `json:"endpoint,omitempty" doc:"S3 service endpoint, optional Azure account endpoint (including the account path for Azurite), or optional GCS endpoint"`
	PublicEndpoint     string `json:"publicEndpoint,omitempty" doc:"Optional external endpoint URL used for 302 presigned GET URLs"`
	Region             string `json:"region,omitempty" doc:"S3 region (default us-east-1)"`
	Bucket             string `json:"bucket,omitempty" doc:"Bucket name for S3/RustFS or GCS"`
	AccessKey          string `json:"accessKey,omitempty" doc:"S3/RustFS access key ID"`
	SecretKey          string `json:"secretKey,omitempty" doc:"S3/RustFS secret access key"`
	PathStyle          *bool  `json:"pathStyle,omitempty" doc:"Use path-style S3 addressing (default true for RustFS/MinIO)"`
	AutoCreateBucket   *bool  `json:"autoCreateBucket,omitempty" doc:"Automatically create bucket if missing (default true)"`
	AccountName        string `json:"accountName,omitempty" doc:"Azure storage account name"`
	Container          string `json:"container,omitempty" doc:"Existing Azure Blob container"`
	Prefix             string `json:"prefix,omitempty" doc:"Optional Azure Blob or GCS object prefix"`
	ServiceAccountJSON string `json:"serviceAccountJson,omitempty" writeOnly:"true" maxLength:"65536" doc:"GCS service account JSON key"`
	AccountKey         string `json:"accountKey,omitempty" writeOnly:"true" doc:"Azure shared key"`
	SASToken           string `json:"sasToken,omitempty" writeOnly:"true" doc:"Azure SAS credential"`
	FSAccelEnabled     *bool  `json:"fsAccelEnabled,omitempty" doc:"Enable internal reverse-proxy file serving on trusted connections"`
	FSAccelPrefix      string `json:"fsAccelPrefix,omitempty" doc:"Internal URI prefix for X-Accel-Redirect"`
	FSAccelHeader      string `json:"fsAccelHeader,omitempty" enum:"X-Accel-Redirect,X-Sendfile" doc:"Defaults to X-Accel-Redirect when enabled"`
}

type UpdateStoragePoolRequest struct {
	AuthMode           *string `json:"authMode,omitempty" enum:"static,aws_default,shared_key,sas,default_credential,service_account_json,adc,anonymous" doc:"Changing credential source removes incompatible stored credentials"`
	Name               *string `json:"name,omitempty" minLength:"1" maxLength:"64" pattern:"^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$"`
	IsDefault          *bool   `json:"isDefault,omitempty"`
	RootDir            *string `json:"rootDir,omitempty"`
	Endpoint           *string `json:"endpoint,omitempty"`
	PublicEndpoint     *string `json:"publicEndpoint,omitempty"`
	Region             *string `json:"region,omitempty"`
	Bucket             *string `json:"bucket,omitempty"`
	AccessKey          *string `json:"accessKey,omitempty"`
	SecretKey          *string `json:"secretKey,omitempty"`
	PathStyle          *bool   `json:"pathStyle,omitempty"`
	AutoCreateBucket   *bool   `json:"autoCreateBucket,omitempty"`
	AccountName        *string `json:"accountName,omitempty"`
	Container          *string `json:"container,omitempty"`
	Prefix             *string `json:"prefix,omitempty"`
	ServiceAccountJSON *string `json:"serviceAccountJson,omitempty" writeOnly:"true" maxLength:"65536" doc:"Replace the GCS service account JSON key"`
	AccountKey         *string `json:"accountKey,omitempty" writeOnly:"true"`
	SASToken           *string `json:"sasToken,omitempty" writeOnly:"true"`
	FSAccelEnabled     *bool   `json:"fsAccelEnabled,omitempty"`
	FSAccelPrefix      *string `json:"fsAccelPrefix,omitempty"`
	FSAccelHeader      *string `json:"fsAccelHeader,omitempty" enum:"X-Accel-Redirect,X-Sendfile"`
}

type StoragePoolTestResponse struct {
	OK        bool   `json:"ok"`
	Driver    string `json:"driver"`
	LatencyMs int64  `json:"latencyMs"`
	Message   string `json:"message"`
}

// --- Durable Async Job & Maintenance Center ---

type AsyncJob struct {
	BindingImpact         *BindingImpactJob `json:"bindingImpact,omitempty"`
	RetentionPreview      *RetentionPreview `json:"retentionPreview,omitempty" doc:"Progress and totals for a read-only retention job. The raw result includes at most 50 sample paths."`
	AcknowledgedAt        *time.Time        `json:"acknowledgedAt,omitempty"`
	AcknowledgedBy        string            `json:"acknowledgedBy,omitempty"`
	AcknowledgementReason string            `json:"acknowledgementReason,omitempty"`
	ID                    string            `json:"id"`
	Kind                  string            `json:"kind" enum:"blob_gc,retention_run,retention_impact,metadata_reindex,webhook_delivery,migration_sync,vulnerability_scan"`
	Status                string            `json:"status" enum:"queued,running,succeeded,failed,dead_letter,canceled"`
	Payload               json.RawMessage   `json:"payload,omitempty"`
	Result                json.RawMessage   `json:"result,omitempty"`
	Attempts              int               `json:"attempts"`
	MaxAttempts           int               `json:"maxAttempts"`
	RunAfter              time.Time         `json:"runAfter"`
	LockedBy              string            `json:"lockedBy,omitempty"`
	LockedAt              *time.Time        `json:"lockedAt,omitempty"`
	LeaseUntil            *time.Time        `json:"leaseUntil,omitempty"`
	LastError             string            `json:"lastError,omitempty"`
	CreatedBy             string            `json:"createdBy"`
	RepoID                string            `json:"repoId,omitempty"`
	StartedAt             *time.Time        `json:"startedAt,omitempty"`
	CompletedAt           *time.Time        `json:"completedAt,omitempty"`
	CreatedAt             time.Time         `json:"createdAt"`
	UpdatedAt             time.Time         `json:"updatedAt"`
}

type AsyncJobList struct {
	Items []AsyncJob `json:"items"`
	Total int64      `json:"total"`
}

type EnqueueJobRequest struct {
	ExpectedUpdatedAt *time.Time `json:"expectedUpdatedAt,omitempty" doc:"Pin a retention preview to this saved policy revision."`
	Kind              string     `json:"kind" required:"true" enum:"blob_gc,retention_run,metadata_reindex"`
	RepoID            string     `json:"repoId,omitempty" doc:"Target repository UUID (required for retention_run and metadata_reindex)"`
	DryRun            bool       `json:"dryRun,omitempty" doc:"Simulate execution without deleting assets or blobs. Required for manually queued retention_run jobs"`
	Limit             int        `json:"limit,omitempty" minimum:"0" maximum:"5000" doc:"Optional batch size for blob_gc"`
	MaxAttempts       int        `json:"maxAttempts,omitempty" minimum:"1" maximum:"10"`
}

type PoolRepositoryUsage struct {
	QuotaWarnPercent  int      `json:"quotaWarnPercent,omitempty"`
	ID                string   `json:"id" format:"uuid"`
	Name              string   `json:"name"`
	AssetCount        int64    `json:"assetCount"`
	UsedBytes         int64    `json:"usedBytes" doc:"Logical asset bytes including duplicate references."`
	QuotaBytes        int64    `json:"quotaBytes"`
	QuotaUsagePercent *float64 `json:"quotaUsagePercent,omitempty" doc:"Omitted for unlimited quota."`
}
type PoolUsageDay struct {
	Day             string     `json:"day" doc:"UTC calendar day"`
	SampledAt       *time.Time `json:"sampledAt,omitempty" doc:"Last sample. When omitted no capacity observation is available."`
	RegisteredBytes int64      `json:"registeredBytes"`
	LogicalBytes    int64      `json:"logicalBytes"`
	RemovedFiles    int64      `json:"removedFiles"`
	RemovedBytes    int64      `json:"removedBytes" doc:"Logical file bytes removed by committed retention plans"`
	RestoredFiles   int64      `json:"restoredFiles"`
	RestoredBytes   int64      `json:"restoredBytes"`
	CollectedBlobs  int64      `json:"collectedBlobs"`
	CollectedBytes  int64      `json:"collectedBytes" doc:"Registered blob sizes after finalized backend deletes, not a measure of provider billing"`
}
type StoragePoolUsage struct {
	LogicalBytes         int64                 `json:"logicalBytes"`
	ActiveBytes          int64                 `json:"activeBytes" doc:"Registered bytes with at least one asset reference"`
	ActiveBlobs          int64                 `json:"activeBlobs"`
	HeldBytes            int64                 `json:"heldBytes" doc:"Registered bytes referenced only by retention recovery holds"`
	HeldBlobs            int64                 `json:"heldBlobs"`
	PendingBytes         int64                 `json:"pendingBytes" doc:"Retired registered bytes waiting for GC finalization, outside physicalBytes"`
	PendingBlobs         int64                 `json:"pendingBlobs"`
	RetryBlobs           int64                 `json:"retryBlobs"`
	History              []PoolUsageDay        `json:"history" doc:"Up to 30 UTC days with samples or events. The current day's observation is live."`
	PoolID               string                `json:"poolId" format:"uuid"`
	MeasuredAt           time.Time             `json:"measuredAt"`
	PhysicalBytes        int64                 `json:"physicalBytes" doc:"Physical size of registered blobs, counted once per pool."`
	BlobCount            int64                 `json:"blobCount"`
	ReclaimableBytes     int64                 `json:"reclaimableBytes" doc:"Unreferenced registered bytes excluding recovery holds. GC rechecks storage aliases and references."`
	ReclaimableBlobCount int64                 `json:"reclaimableBlobCount"`
	Items                []PoolRepositoryUsage `json:"items"`
	Total                int                   `json:"total"`
}

type AsyncJobSummary struct {
	Running              int64 `json:"running"`
	Queued               int64 `json:"queued"`
	Succeeded            int64 `json:"succeeded"`
	OpenFailures         int64 `json:"openFailures"`
	AcknowledgedFailures int64 `json:"acknowledgedFailures"`
}

type JobAcknowledgementRequest struct {
	Acknowledged      bool      `json:"acknowledged" doc:"Acknowledge a failure without changing job status, or reopen its alert"`
	Reason            string    `json:"reason,omitempty" maxLength:"500" doc:"Required when acknowledging a failure"`
	ExpectedUpdatedAt time.Time `json:"expectedUpdatedAt" doc:"Last updatedAt observed by the caller"`
}

type RepositoryQuotaTarget struct {
	RepoID            string    `json:"repoId" format:"uuid"`
	ExpectedUpdatedAt time.Time `json:"expectedUpdatedAt"`
}
type SetRepositoryQuotasRequest struct {
	Targets          []RepositoryQuotaTarget `json:"targets" minItems:"1" maxItems:"100"`
	QuotaBytes       int64                   `json:"quotaBytes" minimum:"0" maximum:"9007199254740991" doc:"Per-repository hard quota in bytes. Zero removes the cap."`
	QuotaWarnPercent int                     `json:"quotaWarnPercent" minimum:"1" maximum:"100"`
}
