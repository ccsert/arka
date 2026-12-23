package spi

import (
	"context"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

// Store interfaces are intentionally small, cohesive, and format-agnostic.

type StoragePoolStore interface {
	EnsureDefaultPool(ctx context.Context, pool domain.StoragePool) (domain.StoragePool, error)
	CreatePool(ctx context.Context, pool domain.StoragePool) (domain.StoragePool, error)
	UpdatePool(ctx context.Context, pool domain.StoragePool) (domain.StoragePool, error)
	DeletePool(ctx context.Context, id domain.PoolID) error
	GetPool(ctx context.Context, id domain.PoolID) (domain.StoragePool, error)
	GetPoolByName(ctx context.Context, name string) (domain.StoragePool, error)
	ListPools(ctx context.Context) ([]domain.StoragePool, error)
	StoragePoolUsageStats(ctx context.Context, poolID domain.PoolID) (domain.StoragePoolUsage, error)
}

type RepositoryStore interface {
	CreateRepository(ctx context.Context, repo domain.Repository) (domain.Repository, error)
	GetRepository(ctx context.Context, id domain.RepoID) (domain.Repository, error)
	GetRepositoryByName(ctx context.Context, name string) (domain.Repository, error)
	ListRepositories(ctx context.Context, formatFilter string, typeFilter string) ([]domain.Repository, error)
	UpdateRepository(ctx context.Context, repo domain.Repository) (domain.Repository, error)
	PromoteRepositoryToHosted(ctx context.Context, id domain.RepoID) (domain.Repository, error)
	DeleteRepository(ctx context.Context, id domain.RepoID) error
}

type ArtifactStore interface {
	UpsertBlob(ctx context.Context, blob domain.Blob) (domain.Blob, error)
	UpsertArtifact(ctx context.Context, art domain.Artifact) (domain.Artifact, error)
	UpsertAsset(ctx context.Context, asset domain.Asset) (domain.Asset, error)
	// TouchProxyAssetCache updates cache metadata only if the observed cache entry still matches.
	TouchProxyAssetCache(ctx context.Context, observed domain.Asset, cachedAt time.Time, etag string) (domain.Asset, bool, error)
	GetAssetByPath(ctx context.Context, repoID domain.RepoID, path string) (domain.Asset, error)
	RecordAssetDownload(ctx context.Context, id domain.AssetID) error
	GetArtifactByID(ctx context.Context, repoID domain.RepoID, id domain.ArtifactID) (domain.Artifact, error)
	ListAssetsByArtifact(ctx context.Context, repoID domain.RepoID, id domain.ArtifactID) ([]domain.Asset, error)
	ListAssetsByArtifactPage(ctx context.Context, repoID domain.RepoID, artifactID domain.ArtifactID, prefix string, limit int, offset int) ([]domain.Asset, int64, error)
	DeleteAssetByPath(ctx context.Context, repoID domain.RepoID, path string) error
	ListAssets(ctx context.Context, repoID domain.RepoID, prefix string, limit int, offset int) ([]domain.Asset, int64, error)
	ListArtifacts(ctx context.Context, repoID domain.RepoID, query string, limit int, offset int) ([]domain.Artifact, int64, error)
	RepositoryStats(ctx context.Context, repoID domain.RepoID) (assetCount int64, totalBytes int64, err error)
	OverviewStats(ctx context.Context) (OverviewStats, error)
}

type VersionOrderedAssetStore interface {
	ListAssetsByVersion(context.Context, domain.RepoID, AssetBrowse) ([]domain.Asset, int64, error)
}

// ArtifactComponentStore backs the human-facing component and version hierarchy.
type ArtifactComponentStore interface {
	ListArtifactComponents(context.Context, domain.RepoID, string, int, int) ([]domain.Artifact, int64, error)
	ListArtifactVersions(context.Context, domain.RepoID, string, string, int, int) ([]domain.Artifact, int64, error)
}

type OverviewStats struct {
	Repositories int64
	Artifacts    int64
	Assets       int64
	UniqueBlobs  int64
	TotalBytes   int64
}

type IdentityStore interface {
	CreateUser(ctx context.Context, user domain.User) (domain.User, error)
	GetUser(ctx context.Context, id domain.UserID) (domain.User, error)
	GetUserByUsername(ctx context.Context, username string) (domain.User, error)
	ListUsers(ctx context.Context) ([]domain.User, error)
	CountUsers(ctx context.Context) (int64, error)
	UpdateUser(ctx context.Context, user domain.User) (domain.User, error)

	CreateAPIToken(ctx context.Context, token domain.APIToken) (domain.APIToken, error)
	FindActiveAPITokenByHash(ctx context.Context, hash string) (domain.APIToken, domain.User, error)
	TouchAPIToken(ctx context.Context, id domain.TokenID) error
	ListUserAPITokens(ctx context.Context, userID domain.UserID) ([]domain.APIToken, error)
	RevokeAPIToken(ctx context.Context, id domain.TokenID) error

	UpsertGrant(ctx context.Context, grant domain.Grant) (domain.Grant, error)
	ListGrantsByRepo(ctx context.Context, repoID domain.RepoID) ([]domain.Grant, error)
	GetUserRepoGrant(ctx context.Context, userID domain.UserID, repoID domain.RepoID) (domain.Grant, bool, error)
	DeleteGrant(ctx context.Context, repoID domain.RepoID, id domain.GrantID) error
}

type MigrationStore interface {
	CreateMigrationSource(ctx context.Context, src domain.MigrationSource) (domain.MigrationSource, error)
	GetMigrationSource(ctx context.Context, id domain.MigrationSourceID) (domain.MigrationSource, error)
	ListMigrationSources(ctx context.Context) ([]domain.MigrationSource, error)
	DeleteMigrationSource(ctx context.Context, id domain.MigrationSourceID) error

	CreateMigrationJob(ctx context.Context, job domain.MigrationJob) (domain.MigrationJob, error)
	GetMigrationJob(ctx context.Context, id domain.MigrationJobID) (domain.MigrationJob, error)
	ListMigrationJobs(ctx context.Context, limit int) ([]domain.MigrationJob, error)
	UpdateMigrationJob(ctx context.Context, job domain.MigrationJob) error
}

type AuditStore interface {
	InsertAuditEvent(ctx context.Context, ev domain.AuditEvent) error
	ListAuditEvents(ctx context.Context, limit int, offset int) ([]domain.AuditEvent, int64, error)
	QueryAuditEvents(ctx context.Context, filter domain.AuditEventFilter) ([]domain.AuditEvent, int64, error)
}

// Store composes the core store interfaces cleanly (6 small cohesive interfaces, not 49).
type Store interface {
	StoragePoolStore
	RepositoryStore
	ArtifactStore
	AssetSearchStore
	AssetTreeStore
	IdentityStore
	MigrationStore
	AuditStore
	Health(ctx context.Context) error
	Close()
}

type RepositoryQuotaStore interface {
	SetRepositoryQuotas(context.Context, domain.RepositoryQuotas) error
}
