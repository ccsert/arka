package api

import (
	"encoding/json"
	"time"
)

type SecurityPolicy struct {
	ID                      string             `json:"id,omitempty" format:"uuid"`
	RepoID                  string             `json:"repoId" format:"uuid"`
	ScanOnPublish           bool               `json:"scanOnPublish" `
	QuarantineEnabled       bool               `json:"quarantineEnabled" `
	BlockSeverity           string             `json:"blockSeverity" enum:"critical,high,medium,low"`
	BlockUnscanned          bool               `json:"blockUnscanned" `
	RequireSignature        bool               `json:"requireSignature" `
	ScannerDriver           string             `json:"scannerDriver" enum:"builtin,trivy,grype"`
	ScannerExecution        string             `json:"scannerExecution" enum:"local,sidecar"`
	PolicyRevision          int64              `json:"policyRevision" doc:"Current repository policy revision, zero when no policy has been persisted"`
	GroupScanReuse          bool               `json:"groupScanReuse" doc:"Allow content evidence reuse across member repositories in a Group"`
	IgnoredVulnerabilityIDs []string           `json:"ignoredVulnerabilityIds"`
	LicensePolicyMode       string             `json:"licensePolicyMode" enum:"off,audit,enforce"`
	AllowedLicenses         []string           `json:"allowedLicenses"`
	DeniedLicenses          []string           `json:"deniedLicenses"`
	BlockUnknownLicense     bool               `json:"blockUnknownLicense"`
	LicenseExemptions       []LicenseExemption `json:"licenseExemptions"`
	CreatedAt               *time.Time         `json:"createdAt,omitempty" `
	UpdatedAt               *time.Time         `json:"updatedAt,omitempty" `
}
type VulnerabilityFinding struct {
	ID               string `json:"id" `
	Severity         string `json:"severity" enum:"critical,high,medium,low,unknown"`
	Package          string `json:"package,omitempty" `
	InstalledVersion string `json:"installedVersion,omitempty" `
	FixedVersion     string `json:"fixedVersion,omitempty" `
	Title            string `json:"title,omitempty" `
	URL              string `json:"url,omitempty" `
}
type VulnerabilityScan struct {
	ID                   string                 `json:"id" format:"uuid"`
	RepoID               string                 `json:"repoId" format:"uuid"`
	AssetID              string                 `json:"assetId,omitempty" format:"uuid"`
	AssetPath            string                 `json:"assetPath" `
	SHA256               string                 `json:"sha256" `
	Scanner              string                 `json:"scanner" `
	Status               string                 `json:"status" enum:"pending,running,completed,failed"`
	CriticalCount        int                    `json:"criticalCount" `
	HighCount            int                    `json:"highCount" `
	MediumCount          int                    `json:"mediumCount" `
	LowCount             int                    `json:"lowCount" `
	UnknownCount         int                    `json:"unknownCount" `
	Findings             []VulnerabilityFinding `json:"findings" `
	ErrorMessage         string                 `json:"errorMessage" `
	PolicyRevision       int64                  `json:"policyRevision" doc:"Repository policy revision observed when recording this scan"`
	ScannerEngine        string                 `json:"scannerEngine,omitempty"`
	ScannerEngineVersion string                 `json:"scannerEngineVersion,omitempty"`
	ScannerDBVersion     string                 `json:"scannerDbVersion,omitempty"`
	Reused               bool                   `json:"reused"`
	ScannedAt            *time.Time             `json:"scannedAt,omitempty" `
	CreatedAt            time.Time              `json:"createdAt" `
	UpdatedAt            time.Time              `json:"updatedAt" `
}
type QuarantineAllowlist struct {
	ID        string     `json:"id" format:"uuid"`
	RepoID    string     `json:"repoId" format:"uuid"`
	CVEID     string     `json:"cveId" `
	AssetPath string     `json:"assetPath" `
	SHA256    string     `json:"sha256" `
	Reason    string     `json:"reason" `
	CreatedBy string     `json:"createdBy" `
	ExpiresAt *time.Time `json:"expiresAt,omitempty" `
	CreatedAt time.Time  `json:"createdAt" `
}
type AssetSBOM struct {
	ID             string          `json:"id" format:"uuid"`
	RepoID         string          `json:"repoId" format:"uuid"`
	AssetID        string          `json:"assetId,omitempty" format:"uuid"`
	AssetPath      string          `json:"assetPath" `
	SHA256         string          `json:"sha256" `
	Format         string          `json:"format" enum:"spdx,cyclonedx"`
	SpecVersion    string          `json:"specVersion" `
	ComponentCount int             `json:"componentCount" `
	Document       json.RawMessage `json:"document" `
	UploadedBy     string          `json:"uploadedBy" `
	CreatedAt      time.Time       `json:"createdAt" `
	UpdatedAt      time.Time       `json:"updatedAt" `
}
type AssetSignature struct {
	ID            string          `json:"id" format:"uuid"`
	RepoID        string          `json:"repoId" format:"uuid"`
	AssetID       string          `json:"assetId,omitempty" format:"uuid"`
	AssetPath     string          `json:"assetPath" `
	SHA256        string          `json:"sha256" `
	Scheme        string          `json:"scheme" enum:"cosign,sigstore,pgp"`
	KeyID         string          `json:"keyId" `
	PublicKeyPEM  string          `json:"publicKeyPem" `
	Signature     string          `json:"signature" `
	TrustedBy     string          `json:"trustedBy,omitempty"`
	PayloadBase64 string          `json:"payloadBase64,omitempty"`
	Payload       json.RawMessage `json:"payload" `
	Verified      bool            `json:"verified" `
	VerifiedAt    *time.Time      `json:"verifiedAt,omitempty" `
	VerifyError   string          `json:"verifyError" `
	CreatedBy     string          `json:"createdBy" `
	CreatedAt     time.Time       `json:"createdAt" `
}
type SigningKey struct {
	ID               string    `json:"id" format:"uuid"`
	Name             string    `json:"name" `
	RepoID           string    `json:"repoId,omitempty" format:"uuid"`
	Algorithm        string    `json:"algorithm" enum:"rsa-2048,rsa-4096,ecdsa-p256"`
	Fingerprint      string    `json:"fingerprint" `
	KeyID            string    `json:"keyId" `
	PublicKeyArmored string    `json:"publicKeyArmored" `
	HasPrivateKey    bool      `json:"hasPrivateKey" `
	Enabled          bool      `json:"enabled" `
	CreatedAt        time.Time `json:"createdAt" `
	UpdatedAt        time.Time `json:"updatedAt" `
}
type SigningPublicKey struct {
	ID               string `json:"id" format:"uuid"`
	Algorithm        string `json:"algorithm" enum:"rsa-2048,rsa-4096,ecdsa-p256"`
	Fingerprint      string `json:"fingerprint" `
	KeyID            string `json:"keyId" `
	PublicKeyArmored string `json:"publicKeyArmored" `
}
type UpsertSecurityPolicyRequest struct {
	LicensePolicyInput
	ScanOnPublish           bool      `json:"scanOnPublish,omitempty" `
	QuarantineEnabled       bool      `json:"quarantineEnabled,omitempty" `
	BlockSeverity           string    `json:"blockSeverity,omitempty" enum:"critical,high,medium,low" default:"critical"`
	BlockUnscanned          bool      `json:"blockUnscanned,omitempty" `
	RequireSignature        bool      `json:"requireSignature,omitempty" `
	ScannerDriver           string    `json:"scannerDriver,omitempty" enum:"builtin,trivy,grype,sidecar" default:"builtin"`
	ScannerExecution        string    `json:"scannerExecution,omitempty" enum:"local,sidecar" doc:"Omit to retain sidecar execution for an existing Grype sidecar policy"`
	GroupScanReuse          *bool     `json:"groupScanReuse,omitempty" doc:"Omit to retain the current value"`
	IgnoredVulnerabilityIDs *[]string `json:"ignoredVulnerabilityIds,omitempty" maxItems:"200" doc:"Omit to retain the current list or pass an empty array to clear it"`
}
type TriggerScanRequest struct {
	AssetPath string                  `json:"assetPath" minLength:"1" maxLength:"4096"`
	SHA256    string                  `json:"sha256,omitempty" pattern:"^[a-fA-F0-9]{64}$"`
	Scanner   string                  `json:"scanner,omitempty" `
	Findings  *[]VulnerabilityFinding `json:"findings,omitempty" `
}
type CreateQuarantineAllowlistRequest struct {
	CVEID     string     `json:"cveId,omitempty" `
	AssetPath string     `json:"assetPath,omitempty" `
	SHA256    string     `json:"sha256,omitempty" pattern:"^[a-fA-F0-9]{64}$"`
	Reason    string     `json:"reason" minLength:"1" maxLength:"2048"`
	ExpiresAt *time.Time `json:"expiresAt,omitempty" `
}
type UpsertSBOMRequest struct {
	AssetPath string          `json:"assetPath" minLength:"1" maxLength:"4096"`
	SHA256    string          `json:"sha256,omitempty" pattern:"^[a-fA-F0-9]{64}$"`
	Format    string          `json:"format" enum:"spdx,cyclonedx"`
	Document  json.RawMessage `json:"document" `
}
type AttachAssetSignatureRequest struct {
	AssetPath     string          `json:"assetPath" minLength:"1" maxLength:"4096"`
	SHA256        string          `json:"sha256,omitempty" pattern:"^[a-fA-F0-9]{64}$"`
	Scheme        string          `json:"scheme" enum:"cosign,sigstore,pgp"`
	KeyID         string          `json:"keyId,omitempty" `
	PublicKeyPEM  string          `json:"publicKeyPem,omitempty" `
	Signature     string          `json:"signature,omitempty" `
	PayloadBase64 string          `json:"payloadBase64,omitempty" doc:"Exact signed JSON bytes in standard base64"`
	Payload       json.RawMessage `json:"payload,omitempty" `
}
type GenerateSigningKeyRequest struct {
	Name      string `json:"name" minLength:"1" maxLength:"200"`
	Algorithm string `json:"algorithm" enum:"rsa-2048,rsa-4096,ecdsa-p256"`
	RepoID    string `json:"repoId,omitempty" format:"uuid"`
	Staged    bool   `json:"staged,omitempty" doc:"Generate an inactive repository key so clients can trust its public key before activation"`
}
type VulnerabilityScanList struct {
	Items []VulnerabilityScan `json:"items"`
	Total int64               `json:"total"`
}
type QuarantineAllowlistList struct {
	Items []QuarantineAllowlist `json:"items"`
	Total int64                 `json:"total"`
}
type AssetSBOMList struct {
	Items []AssetSBOM `json:"items"`
	Total int64       `json:"total"`
}
type AssetSignatureList struct {
	Items []AssetSignature `json:"items"`
	Total int64            `json:"total"`
}

type AssetEvidenceStatus struct {
	Path              string `json:"path"`
	SHA256            string `json:"sha256"`
	ScanStatus        string `json:"scanStatus" enum:"unscanned,pending,running,completed,failed"`
	CriticalCount     int    `json:"criticalCount"`
	HighCount         int    `json:"highCount"`
	VerifiedSignature bool   `json:"verifiedSignature" doc:"Whether a trusted signature satisfies the repository download signature check"`
}

type AssetEvidenceStatusList struct {
	Items []AssetEvidenceStatus `json:"items" doc:"Evidence for requested paths whose SHA-256 still matches the current asset"`
	Total int64                 `json:"total"`
}
type SigningKeyList struct {
	Items []SigningKey `json:"items"`
	Total int64        `json:"total"`
}
