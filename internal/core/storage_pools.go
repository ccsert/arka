package core

import (
	"context"
	"encoding/json"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/observability"
	"github.com/ccsert/arka/internal/spi"
)

type StoragePoolConfigSummary struct {
	AuthMode                                                string
	RootDir, Endpoint, PublicEndpoint, Region, Bucket       string
	PathStyle, AutoCreateBucket, HasAccessKey, HasSecretKey bool
	AccountName, Container, Prefix                          string
	HasAccountKey, HasSASToken, HasServiceAccountJSON       bool
	FSAccelEnabled                                          bool
	FSAccelPrefix, FSAccelHeader                            string
}

type StoragePoolConfigPatch struct {
	AuthMode                                                                 *string
	RootDir, Endpoint, PublicEndpoint, Region, Bucket, AccessKey, SecretKey  *string
	PathStyle, AutoCreateBucket                                              *bool
	AccountName, Container, Prefix, AccountKey, SASToken, ServiceAccountJSON *string
	FSAccelEnabled                                                           *bool
	FSAccelPrefix, FSAccelHeader                                             *string
}

type StoragePoolInput struct {
	Name, Driver string
	IsDefault    bool
	Config       StoragePoolConfigPatch
}

type UpdateStoragePoolInput struct {
	Name      *string
	IsDefault *bool
	Config    StoragePoolConfigPatch
}

type StoragePoolView struct {
	ID                   domain.PoolID
	Name, Driver         string
	IsDefault            bool
	Config               StoragePoolConfigSummary
	Capabilities         StoragePoolCapabilities
	Usage                domain.StoragePoolUsage
	CreatedAt, UpdatedAt time.Time
}

type StoragePoolCapabilities struct {
	UploadStaging, GenerationCleanup, PresignedDownload bool
}

// storagePoolCapabilities describes features provided by the configured driver
// and authentication mode. A pool health check is a separate operation.
func storagePoolCapabilities(driver, authMode string) StoragePoolCapabilities {
	switch driver {
	case "fs":
		return StoragePoolCapabilities{UploadStaging: true, GenerationCleanup: true}
	case "s3":
		return StoragePoolCapabilities{UploadStaging: true, GenerationCleanup: true, PresignedDownload: true}
	case "azure_blob":
		return StoragePoolCapabilities{UploadStaging: true, GenerationCleanup: true, PresignedDownload: authMode == "shared_key"}
	case "gcs":
		return StoragePoolCapabilities{UploadStaging: true, GenerationCleanup: true, PresignedDownload: authMode == "service_account_json"}
	default:
		return StoragePoolCapabilities{}
	}
}

type poolConfig struct {
	AuthMode             string `json:"authMode,omitempty"`
	RootDir              string `json:"rootDir,omitempty"`
	Endpoint             string `json:"endpoint,omitempty"`
	PublicEndpoint       string `json:"publicEndpoint,omitempty"`
	Region               string `json:"region,omitempty"`
	Bucket               string `json:"bucket,omitempty"`
	AccessKey            string `json:"accessKey,omitempty"`
	SecretKey            string `json:"secretKey,omitempty"`
	PathStyle            *bool  `json:"pathStyle,omitempty"`
	AutoCreateBucket     *bool  `json:"autoCreateBucket,omitempty"`
	MultipartThreshold   int64  `json:"multipartThreshold,omitempty"`
	PartSize             int64  `json:"partSize,omitempty"`
	MultipartConcurrency int    `json:"multipartConcurrency,omitempty"`
	AccountName          string `json:"accountName,omitempty"`
	Container            string `json:"container,omitempty"`
	Prefix               string `json:"prefix,omitempty"`
	AccountKey           string `json:"accountKey,omitempty"`
	ServiceAccountJSON   string `json:"serviceAccountJson,omitempty"`
	SASToken             string `json:"sasToken,omitempty"`
	FSAccelEnabled       bool   `json:"fsAccelEnabled,omitempty"`
	FSAccelPrefix        string `json:"fsAccelPrefix,omitempty"`
	FSAccelHeader        string `json:"fsAccelHeader,omitempty"`
}

func patchedValue[T any](old T, patch *T) T {
	if patch != nil {
		return *patch
	}
	return old
}

func mergePoolConfig(driver string, existing json.RawMessage, patch StoragePoolConfigPatch) (json.RawMessage, error) {
	if driver != "gcs" && patchedValue("", patch.ServiceAccountJSON) != "" {
		return nil, domain.InvalidInput("serviceAccountJson applies only to GCS storage pools")
	}
	var c poolConfig
	if len(existing) != 0 {
		if err := json.Unmarshal(existing, &c); err != nil {
			return nil, domain.Internal("decode storage pool config", err)
		}
	}
	switch driver {
	case "fs":
		if patch.AuthMode != nil && *patch.AuthMode != "" {
			return nil, domain.InvalidInput("authMode applies only to object storage pools")
		}
		c = poolConfig{
			RootDir: patchedValue(c.RootDir, patch.RootDir), FSAccelEnabled: patchedValue(c.FSAccelEnabled, patch.FSAccelEnabled),
			FSAccelPrefix: patchedValue(c.FSAccelPrefix, patch.FSAccelPrefix), FSAccelHeader: patchedValue(c.FSAccelHeader, patch.FSAccelHeader),
		}
		if c.FSAccelEnabled && c.FSAccelHeader == "" {
			c.FSAccelHeader = "X-Accel-Redirect"
		}
	case "s3":
		c.Endpoint = patchedValue(c.Endpoint, patch.Endpoint)
		c.PublicEndpoint = patchedValue(c.PublicEndpoint, patch.PublicEndpoint)
		c.Region = patchedValue(c.Region, patch.Region)
		c.Bucket = patchedValue(c.Bucket, patch.Bucket)
		if err := c.patchS3Auth(patch); err != nil {
			return nil, err
		}
		if patch.PathStyle != nil {
			c.PathStyle = patch.PathStyle
		} else if len(existing) == 0 {
			pathStyle := true
			c.PathStyle = &pathStyle
		}
		if patch.AutoCreateBucket != nil {
			c.AutoCreateBucket = patch.AutoCreateBucket
		}
		if c.Region == "" {
			c.Region = "us-east-1"
		}
	case "azure_blob":
		c.AccountName = patchedValue(c.AccountName, patch.AccountName)
		c.Container = patchedValue(c.Container, patch.Container)
		c.Endpoint = patchedValue(c.Endpoint, patch.Endpoint)
		c.Prefix = patchedValue(c.Prefix, patch.Prefix)
		if err := c.patchAzureAuth(patch); err != nil {
			return nil, err
		}
	case "gcs":
		c.Bucket = patchedValue(c.Bucket, patch.Bucket)
		c.Endpoint = patchedValue(c.Endpoint, patch.Endpoint)
		c.PublicEndpoint = patchedValue(c.PublicEndpoint, patch.PublicEndpoint)
		c.Prefix = patchedValue(c.Prefix, patch.Prefix)
		mode := patchedValue(c.AuthMode, patch.AuthMode)
		if mode == "" {
			mode = "adc"
		}
		if mode != c.AuthMode {
			c.ServiceAccountJSON = ""
		}
		c.AuthMode = mode
		c.ServiceAccountJSON = patchedValue(c.ServiceAccountJSON, patch.ServiceAccountJSON)
	default:
		return nil, domain.InvalidInput("storage pool driver must be fs, s3, azure_blob or gcs")
	}
	return json.Marshal(c)
}

func (c *poolConfig) patchAzureAuth(patch StoragePoolConfigPatch) error {
	mode := patchedValue(c.AuthMode, patch.AuthMode)
	if mode == "" {
		mode = "shared_key"
	}
	if mode != c.AuthMode {
		c.AccountKey, c.SASToken = "", ""
	}
	c.AuthMode = mode
	c.AccountKey = patchedValue(c.AccountKey, patch.AccountKey)
	c.SASToken = patchedValue(c.SASToken, patch.SASToken)
	switch mode {
	case "shared_key":
		if c.AccountKey == "" || c.SASToken != "" {
			return domain.InvalidInput("shared_key requires only accountKey")
		}
	case "sas":
		if c.SASToken == "" || c.AccountKey != "" {
			return domain.InvalidInput("sas requires only sasToken")
		}
	case "default_credential":
		if c.AccountKey != "" || c.SASToken != "" {
			return domain.InvalidInput("default_credential cannot include stored Azure credentials")
		}
	default:
		return domain.InvalidInput("unsupported Azure Blob authMode")
	}
	return nil
}

// Historical S3 configurations contain static keys without an authMode.
func (c poolConfig) s3AuthMode() string {
	if c.AuthMode == "" {
		return "static"
	}
	return c.AuthMode
}

func (c *poolConfig) patchS3Auth(patch StoragePoolConfigPatch) error {
	c.AuthMode = patchedValue(c.s3AuthMode(), patch.AuthMode)
	switch c.AuthMode {
	case "static":
		c.AccessKey = patchedValue(c.AccessKey, patch.AccessKey)
		c.SecretKey = patchedValue(c.SecretKey, patch.SecretKey)
		if c.AccessKey == "" || c.SecretKey == "" {
			return domain.InvalidInput("static S3 authentication requires accessKey and secretKey")
		}
	case "aws_default":
		if patchedValue("", patch.AccessKey) != "" || patchedValue("", patch.SecretKey) != "" {
			return domain.InvalidInput("aws_default cannot include static S3 credentials")
		}
		c.AccessKey, c.SecretKey = "", ""
	default:
		return domain.InvalidInput("unsupported S3 authMode")
	}
	return nil
}

func (k *Kernel) poolView(ctx context.Context, pool domain.StoragePool) (StoragePoolView, error) {
	usage, err := k.store.StoragePoolUsageStats(ctx, pool.ID)
	if err != nil {
		return StoragePoolView{}, err
	}
	return poolViewWithUsage(pool, usage)
}
func poolViewWithUsage(pool domain.StoragePool, usage domain.StoragePoolUsage) (StoragePoolView, error) {
	var c poolConfig
	if err := json.Unmarshal(pool.Config, &c); err != nil {
		return StoragePoolView{}, domain.Internal("decode storage pool config", err)
	}
	config := StoragePoolConfigSummary{RootDir: c.RootDir, Endpoint: c.Endpoint, PublicEndpoint: c.PublicEndpoint,
		Region: c.Region, Bucket: c.Bucket, PathStyle: patchedValue(false, c.PathStyle),
		AutoCreateBucket: pool.Driver == "s3" && patchedValue(true, c.AutoCreateBucket),
		HasAccessKey:     c.AccessKey != "", HasSecretKey: c.SecretKey != ""}
	if pool.Driver == "s3" {
		config.AuthMode = c.s3AuthMode()
	}
	if pool.Driver == "azure_blob" {
		config.AuthMode = c.AuthMode
		config.AccountName, config.Container, config.Prefix = c.AccountName, c.Container, c.Prefix
		config.HasAccountKey, config.HasSASToken = c.AccountKey != "", c.SASToken != ""
	}
	if pool.Driver == "gcs" {
		config.AuthMode, config.Prefix = c.AuthMode, c.Prefix
		config.HasServiceAccountJSON = c.ServiceAccountJSON != ""
	}
	if pool.Driver == "fs" {
		config.FSAccelEnabled, config.FSAccelPrefix, config.FSAccelHeader = c.FSAccelEnabled, c.FSAccelPrefix, c.FSAccelHeader
	}
	return StoragePoolView{ID: pool.ID, Name: pool.Name, Driver: pool.Driver, IsDefault: pool.IsDefault,
		Config: config, Capabilities: storagePoolCapabilities(pool.Driver, config.AuthMode),
		Usage: usage, CreatedAt: pool.CreatedAt, UpdatedAt: pool.UpdatedAt}, nil
}

func (k *Kernel) CreateStoragePool(ctx context.Context, actor domain.Principal, in StoragePoolInput) (StoragePoolView, error) {
	if err := auth.RequireAdmin(actor); err != nil {
		return StoragePoolView{}, err
	}
	return k.saveStoragePool(ctx, domain.StoragePool{Name: in.Name, Driver: in.Driver, IsDefault: in.IsDefault}, in.Config)
}

func (k *Kernel) UpdateStoragePool(ctx context.Context, actor domain.Principal, id domain.PoolID, in UpdateStoragePoolInput) (StoragePoolView, error) {
	if err := auth.RequireAdmin(actor); err != nil {
		return StoragePoolView{}, err
	}
	p, err := k.store.GetPool(ctx, id)
	if err != nil {
		return StoragePoolView{}, err
	}
	p.Name = patchedValue(p.Name, in.Name)
	p.IsDefault = patchedValue(p.IsDefault, in.IsDefault)
	return k.saveStoragePool(ctx, p, in.Config)
}

func (k *Kernel) saveStoragePool(ctx context.Context, p domain.StoragePool, patch StoragePoolConfigPatch) (StoragePoolView, error) {
	if !validRepoNameRe.MatchString(p.Name) {
		return StoragePoolView{}, domain.InvalidInput("invalid storage pool name")
	}
	raw, err := mergePoolConfig(p.Driver, p.Config, patch)
	if err != nil {
		return StoragePoolView{}, err
	}
	p.Config = raw
	bs, err := k.buildBlobStore(ctx, p)
	if err != nil {
		return StoragePoolView{}, err
	}

	k.poolOps.Lock()
	defer k.poolOps.Unlock()
	if p.ID.IsZero() {
		p, err = k.store.CreatePool(ctx, p)
	} else {
		p, err = k.store.UpdatePool(ctx, p)
	}
	if err != nil {
		return StoragePoolView{}, err
	}
	k.poolMu.Lock()
	k.poolCache[p.ID] = k.cacheBlobStore(bs, p.UpdatedAt)
	if p.IsDefault {
		k.defaultPoolID = p.ID
	}
	k.poolMu.Unlock()
	return k.poolView(ctx, p)
}

func (k *Kernel) DeleteStoragePool(ctx context.Context, actor domain.Principal, id domain.PoolID) error {
	if err := auth.RequireAdmin(actor); err != nil {
		return err
	}
	k.poolOps.Lock()
	defer k.poolOps.Unlock()
	if err := k.store.DeletePool(ctx, id); err != nil {
		return err
	}
	k.poolMu.Lock()
	delete(k.poolCache, id)
	k.poolMu.Unlock()
	return nil
}

func (k *Kernel) GetStoragePoolWithUsage(ctx context.Context, actor domain.Principal, id domain.PoolID) (StoragePoolView, error) {
	if err := auth.RequireAdmin(actor); err != nil {
		return StoragePoolView{}, err
	}
	p, err := k.store.GetPool(ctx, id)
	if err != nil {
		return StoragePoolView{}, err
	}
	return k.poolView(ctx, p)
}

func (k *Kernel) ListStoragePoolsWithUsage(ctx context.Context, actor domain.Principal) ([]StoragePoolView, error) {
	if err := auth.RequireAdmin(actor); err != nil {
		return nil, err
	}
	pools, err := k.store.ListPools(ctx)
	if err != nil {
		return nil, err
	}
	var usage map[domain.PoolID]domain.StoragePoolUsage
	if batch, ok := k.store.(interface {
		ListPoolUsage(context.Context) (map[domain.PoolID]domain.StoragePoolUsage, error)
	}); ok {
		usage, err = batch.ListPoolUsage(ctx)
		if err != nil {
			return nil, err
		}
	}
	items := make([]StoragePoolView, 0, len(pools))
	for _, p := range pools {
		var item StoragePoolView
		if usage != nil {
			item, err = poolViewWithUsage(p, usage[p.ID])
		} else {
			item, err = k.poolView(ctx, p)
		}
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, nil
}

func (k *Kernel) TestStoragePool(ctx context.Context, actor domain.Principal, id domain.PoolID) (domain.StoragePoolTestResult, error) {
	if err := auth.RequireAdmin(actor); err != nil {
		return domain.StoragePoolTestResult{}, err
	}
	pool, err := k.store.GetPool(ctx, id)
	if err != nil {
		return domain.StoragePoolTestResult{}, err
	}
	check := readinessCheck(ctx, "blob_store", func(ctx context.Context) error {
		store, err := k.buildBlobStore(ctx, pool)
		if err != nil {
			return err
		}
		return store.Health(ctx)
	})
	return domain.StoragePoolTestResult{OK: check.Status == "ok", Driver: pool.Driver,
		LatencyMs: check.LatencyMs, Message: check.Message}, nil
}

func (k *Kernel) cacheBlobStore(raw spi.BlobStore, updated time.Time) cachedBlobStore {
	redirect, _ := raw.(spi.InternalRedirectBlobStore)
	return cachedBlobStore{store: observability.InstrumentBlobStore(raw, k.metrics, k.tracer), redirect: redirect, updatedAt: updated, checkedAt: time.Now()}
}

type cachedBlobStore struct {
	redirect             spi.InternalRedirectBlobStore
	store                spi.BlobStore
	updatedAt, checkedAt time.Time
}

type defaultPoolReader interface {
	GetDefaultPool(context.Context) (domain.StoragePool, error)
}

func (k *Kernel) resolveDefaultPoolID(ctx context.Context) (domain.PoolID, error) {
	if reader, ok := k.store.(defaultPoolReader); ok {
		pool, err := reader.GetDefaultPool(ctx)
		if err != nil {
			return domain.PoolID{}, err
		}
		k.poolMu.Lock()
		k.defaultPoolID = pool.ID
		k.poolMu.Unlock()
		return pool.ID, nil
	}
	k.poolMu.RLock()
	defer k.poolMu.RUnlock()
	return k.defaultPoolID, nil
}

func (k *Kernel) buildBlobStore(ctx context.Context, pool domain.StoragePool) (spi.BlobStore, error) {
	if k.blobStores == nil {
		return nil, domain.StorageError("blob store registry unavailable", nil)
	}
	built, err := k.blobStores.Build(ctx, pool.Driver, pool.Config)
	if err != nil {
		if domain.IsCode(err, domain.ErrCodeInvalidInput) {
			return nil, err
		}
		// Driver errors may include endpoints or credentials from third-party responses.
		return nil, domain.StorageError("initialize blob store for pool", err)
	}
	return built, nil
}

func (k *Kernel) blobStoreForPool(ctx context.Context, id domain.PoolID) (spi.BlobStore, error) {
	entry, err := k.blobStoreEntry(ctx, id)
	return entry.store, err
}
func (k *Kernel) blobStoreEntry(ctx context.Context, id domain.PoolID) (cachedBlobStore, error) {
	const refreshInterval = 2 * time.Second
	_, refresh := k.store.(defaultPoolReader)
	cached := func() cachedBlobStore {
		k.poolMu.RLock()
		defer k.poolMu.RUnlock()
		return k.poolCache[id]
	}
	entry := cached()
	if entry.store != nil && (!refresh || time.Since(entry.checkedAt) < refreshInterval) {
		return entry, nil
	}
	k.poolOps.Lock()
	defer k.poolOps.Unlock()
	entry = cached()
	if entry.store != nil && time.Since(entry.checkedAt) < refreshInterval {
		return entry, nil
	}
	p, err := k.store.GetPool(ctx, id)
	if err != nil {
		return cachedBlobStore{}, err
	}
	if entry.store == nil || !p.UpdatedAt.Equal(entry.updatedAt) {
		raw, err := k.buildBlobStore(ctx, p)
		if err != nil {
			return cachedBlobStore{}, err
		}
		entry = k.cacheBlobStore(raw, p.UpdatedAt)
	}
	entry.checkedAt = time.Now()
	k.poolMu.Lock()
	k.poolCache[id] = entry
	k.poolMu.Unlock()
	return entry, nil
}

func (k *Kernel) StoragePoolUsage(ctx context.Context, p domain.Principal, id domain.PoolID) (domain.PoolUsageDetail, error) {
	if err := auth.RequireAdmin(p); err != nil {
		return domain.PoolUsageDetail{}, err
	}
	s, ok := k.store.(interface {
		PoolUsageDetail(context.Context, domain.PoolID) (domain.PoolUsageDetail, error)
	})
	if !ok {
		return domain.PoolUsageDetail{}, domain.StorageError("storage pool inventory unavailable", nil)
	}
	return s.PoolUsageDetail(ctx, id)
}
