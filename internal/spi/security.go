package spi

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
)

type ScannerEvidenceStore interface {
	GetScannerEvidence(context.Context, string, string, string, string, bool) (domain.ScannerEvidence, error)
	GetLatestScannerEvidence(context.Context, string, string) (domain.ScannerEvidence, error)
	GetScannerFindings(context.Context, string, string) ([]domain.VulnerabilityFinding, error)
	CompleteScannerScan(context.Context, domain.VulnerabilityScan, domain.ScannerEvidence) (domain.VulnerabilityScan, error)
}

type LicenseEvidenceStore interface {
	ReadLicenseEvidence(context.Context, []domain.Asset, bool) ([]*domain.LicenseEvidence, error)
}

type AssetEvidenceKey struct {
	Path   string
	SHA256 string
}

type AssetEvidenceStatus struct {
	AssetEvidenceKey
	ScanStatus        string
	CriticalCount     int
	HighCount         int
	VerifiedSignature bool
}

type SecurityStore interface {
	ReadAssetSecuritySummary(context.Context, domain.Asset) (domain.AssetSecuritySummary, error)
	ListAssetEvidenceStatuses(context.Context, domain.RepoID, []AssetEvidenceKey) ([]AssetEvidenceStatus, error)
	GetSecurityPolicyByRepo(context.Context, domain.RepoID) (domain.SecurityPolicy, error)
	UpdateSecurityPolicy(context.Context, domain.RepoID, func(domain.SecurityPolicy) (domain.SecurityPolicy, error)) (domain.SecurityPolicy, error)
	QueueVulnerabilityScan(context.Context, domain.VulnerabilityScan, domain.AsyncJob) (domain.VulnerabilityScan, error)
	SaveVulnerabilityScan(context.Context, domain.VulnerabilityScan) (domain.VulnerabilityScan, error)
	GetVulnerabilityScan(context.Context, domain.VulnerabilityScanID) (domain.VulnerabilityScan, error)
	GetLatestCompletedScan(context.Context, domain.RepoID, string, string, []string) (domain.VulnerabilityScan, error)
	ListVulnerabilityScans(context.Context, domain.RepoID, string, int, int) ([]domain.VulnerabilityScan, int64, error)
	ListQuarantineAllowlists(context.Context, domain.RepoID) ([]domain.QuarantineAllowlist, error)
	CreateQuarantineAllowlist(context.Context, domain.QuarantineAllowlist) (domain.QuarantineAllowlist, error)
	DeleteQuarantineAllowlist(context.Context, domain.RepoID, domain.QuarantineAllowlistID) error
	ListAssetSBOMs(context.Context, domain.RepoID, string) ([]domain.AssetSBOM, error)
	UpsertAssetSBOM(context.Context, domain.AssetSBOM) (domain.AssetSBOM, error)
	DeleteAssetSBOM(context.Context, domain.RepoID, domain.SBOMID) error
	ListAssetSignatures(context.Context, domain.RepoID, string) ([]domain.AssetSignature, error)
	CreateAssetSignature(context.Context, domain.AssetSignature) (domain.AssetSignature, error)
	DeleteAssetSignature(context.Context, domain.RepoID, domain.AssetSignatureID) error
	HasVerifiedSignature(context.Context, domain.RepoID, string, string) (bool, error)
	ListSigningKeys(context.Context) ([]domain.SigningKey, error)
	CreateSigningKey(context.Context, domain.SigningKey) (domain.SigningKey, error)
	GetSigningKey(context.Context, domain.SigningKeyID) (domain.SigningKey, error)
	GetActiveSigningKeyForRepo(context.Context, domain.RepoID) (domain.SigningKey, error)
	DeleteSigningKey(context.Context, domain.SigningKeyID) error
}

type DownloadGuard interface {
	CheckDownload(context.Context, domain.Repository, domain.Asset) error
}

// DownloadDeliveryGuard checks a concrete asset and determines which delivery
// options preserve the decision made by the download policy snapshot.
type DownloadDeliveryGuard interface {
	CheckDownloadDelivery(context.Context, domain.Repository, domain.Asset) (DownloadDelivery, error)
}

type DownloadDelivery struct {
	AllowPresign bool
	NoStore      bool
}

// UnbufferedDownloadGuard determines whether policy allows delivery before the
// complete asset and its digest are available for CheckDownload.
type UnbufferedDownloadGuard interface {
	AllowUnbufferedDownload(context.Context, domain.Repository) (bool, error)
}

type MetadataSigner interface {
	SignClearsign(context.Context, domain.Repository, []byte) ([]byte, bool, error)
	SignDetachedASCII(context.Context, domain.Repository, []byte) ([]byte, bool, error)
	PublicKeyArmored(context.Context, domain.Repository) ([]byte, bool, error)
}

// RepositoryPublishTokenIssuer is available to native protocols that verify a
// signed login proof before exchanging it for a repository-scoped token.
type RepositoryPublishTokenIssuer interface {
	IssueRepositoryPublishToken(context.Context, domain.Repository, domain.UserID, [32]byte) (string, error)
}

type ScanJobPayload struct {
	ScanID    domain.VulnerabilityScanID `json:"scanId"`
	RepoID    domain.RepoID              `json:"repoId"`
	AssetID   domain.AssetID             `json:"assetId"`
	AssetPath string                     `json:"assetPath"`
	SHA256    string                     `json:"sha256"`
	Scanner   string                     `json:"scanner"`
}

type AssetPublishedDetail struct {
	RepoID       domain.RepoID  `json:"repoId"`
	AssetID      domain.AssetID `json:"assetId"`
	Path         string         `json:"path"`
	SHA256       string         `json:"sha256"`
	Format       string         `json:"format"`
	IsProxyCache bool           `json:"isProxyCache"`
}

type internalAssetReadKey struct{}

// WithInternalAssetRead marks background maintenance reads (e.g. admin metadata reindexing)
// so internal kernel tasks can inspect blobs even when client download quarantine is enabled.
func WithInternalAssetRead(ctx context.Context) context.Context {
	return context.WithValue(ctx, internalAssetReadKey{}, true)
}

func IsInternalAssetRead(ctx context.Context) bool {
	v, _ := ctx.Value(internalAssetReadKey{}).(bool)
	return v
}
