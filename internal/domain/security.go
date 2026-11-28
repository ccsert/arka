package domain

import (
	"database/sql/driver"
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

type Severity string

const (
	SeverityCritical Severity = "critical"
	SeverityHigh     Severity = "high"
	SeverityMedium   Severity = "medium"
	SeverityLow      Severity = "low"
	SeverityUnknown  Severity = "unknown"
)

func (s Severity) Rank() int {
	switch s {
	case SeverityCritical:
		return 4
	case SeverityHigh:
		return 3
	case SeverityMedium:
		return 2
	case SeverityLow:
		return 1
	default:
		return 0
	}
}

type SecurityPolicy struct {
	ID                                                                 SecurityPolicyID
	RepoID                                                             RepoID
	ScanOnPublish, QuarantineEnabled, BlockUnscanned, RequireSignature bool
	BlockSeverity                                                      Severity
	ScannerDriver                                                      string
	PolicyRevision                                                     int64
	GroupScanReuse                                                     bool
	IgnoredVulnerabilityIDs                                            []string
	LicensePolicy                                                      LicensePolicy
	CreatedAt, UpdatedAt                                               time.Time
}

type VulnerabilityFinding struct {
	ID                                                  string
	Severity                                            Severity
	Package, InstalledVersion, FixedVersion, Title, URL string
}

type AssetSecuritySummary struct {
	LatestScanStatus                                string
	CriticalCount, HighCount, MediumCount, LowCount int
	SBOMCount, VerifiedSignatures                   int
	Quarantined                                     bool
	QuarantineReason                                string
	License                                         *LicenseAssessment
}

type VulnerabilityScan struct {
	ID                                                            VulnerabilityScanID
	RepoID                                                        RepoID
	AssetID                                                       *AssetID
	AssetPath, SHA256, Scanner, Status                            string
	CriticalCount, HighCount, MediumCount, LowCount, UnknownCount int
	Findings                                                      []VulnerabilityFinding
	ErrorMessage                                                  string
	PolicyRevision                                                int64
	ScannerEngine, ScannerEngineVersion, ScannerDBVersion         string
	ScannerInputProfile                                           string
	Reused                                                        bool
	ScannedAt                                                     *time.Time
	CreatedAt, UpdatedAt                                          time.Time
}

type ScannerEvidence struct {
	SHA256, InputProfile, Engine, EngineVersion, DBVersion string
	DBBuiltAt, CreatedAt                                   time.Time
	Findings                                               []VulnerabilityFinding
	CycloneDX, SPDX                                        json.RawMessage
	CycloneDXDigest, SPDXDigest                            string
}

type QuarantineAllowlist struct {
	ID                                          QuarantineAllowlistID
	RepoID                                      RepoID
	CVEID, AssetPath, SHA256, Reason, CreatedBy string
	ExpiresAt                                   *time.Time
	CreatedAt                                   time.Time
}

type AssetSBOM struct {
	ID                                     SBOMID
	RepoID                                 RepoID
	AssetID                                *AssetID
	AssetPath, SHA256, Format, SpecVersion string
	ComponentCount                         int
	Document                               json.RawMessage
	UploadedBy                             string
	CreatedAt, UpdatedAt                   time.Time
}

type AssetSignature struct {
	ID                                                        AssetSignatureID
	RepoID                                                    RepoID
	AssetID                                                   *AssetID
	AssetPath, SHA256, Scheme, KeyID, PublicKeyPEM, Signature string
	Payload                                                   json.RawMessage
	PayloadRaw                                                []byte
	TrustedBy                                                 string
	Verified                                                  bool
	VerifiedAt                                                *time.Time
	VerifyError, CreatedBy                                    string
	CreatedAt                                                 time.Time
}

type SigningKey struct {
	ID                                                             SigningKeyID
	Name                                                           string
	RepoID                                                         *RepoID
	Algorithm, Fingerprint, KeyID, PublicKeyArmored, PrivateKeyPEM string
	Enabled                                                        bool
	CreatedAt, UpdatedAt                                           time.Time
}

type SecurityPolicyID struct{ uuid.UUID }

func NewSecurityPolicyID() SecurityPolicyID { return SecurityPolicyID{uuid.New()} }
func ParseSecurityPolicyID(s string) (SecurityPolicyID, error) {
	v, err := uuid.Parse(s)
	return SecurityPolicyID{v}, err
}
func (id SecurityPolicyID) IsZero() bool                 { return id.UUID == uuid.Nil }
func (id *SecurityPolicyID) Scan(src any) error          { return scanUUID(&id.UUID, src) }
func (id SecurityPolicyID) Value() (driver.Value, error) { return id.UUID.String(), nil }

type VulnerabilityScanID struct{ uuid.UUID }

func NewVulnerabilityScanID() VulnerabilityScanID { return VulnerabilityScanID{uuid.New()} }
func ParseVulnerabilityScanID(s string) (VulnerabilityScanID, error) {
	v, err := uuid.Parse(s)
	return VulnerabilityScanID{v}, err
}
func (id VulnerabilityScanID) IsZero() bool                 { return id.UUID == uuid.Nil }
func (id *VulnerabilityScanID) Scan(src any) error          { return scanUUID(&id.UUID, src) }
func (id VulnerabilityScanID) Value() (driver.Value, error) { return id.UUID.String(), nil }

type QuarantineAllowlistID struct{ uuid.UUID }

func NewQuarantineAllowlistID() QuarantineAllowlistID { return QuarantineAllowlistID{uuid.New()} }
func ParseQuarantineAllowlistID(s string) (QuarantineAllowlistID, error) {
	v, err := uuid.Parse(s)
	return QuarantineAllowlistID{v}, err
}
func (id QuarantineAllowlistID) IsZero() bool                 { return id.UUID == uuid.Nil }
func (id *QuarantineAllowlistID) Scan(src any) error          { return scanUUID(&id.UUID, src) }
func (id QuarantineAllowlistID) Value() (driver.Value, error) { return id.UUID.String(), nil }

type SBOMID struct{ uuid.UUID }

func NewSBOMID() SBOMID { return SBOMID{uuid.New()} }
func ParseSBOMID(s string) (SBOMID, error) {
	v, err := uuid.Parse(s)
	return SBOMID{v}, err
}
func (id SBOMID) IsZero() bool                 { return id.UUID == uuid.Nil }
func (id *SBOMID) Scan(src any) error          { return scanUUID(&id.UUID, src) }
func (id SBOMID) Value() (driver.Value, error) { return id.UUID.String(), nil }

type AssetSignatureID struct{ uuid.UUID }

func NewAssetSignatureID() AssetSignatureID { return AssetSignatureID{uuid.New()} }
func ParseAssetSignatureID(s string) (AssetSignatureID, error) {
	v, err := uuid.Parse(s)
	return AssetSignatureID{v}, err
}
func (id AssetSignatureID) IsZero() bool                 { return id.UUID == uuid.Nil }
func (id *AssetSignatureID) Scan(src any) error          { return scanUUID(&id.UUID, src) }
func (id AssetSignatureID) Value() (driver.Value, error) { return id.UUID.String(), nil }

type SigningKeyID struct{ uuid.UUID }

func NewSigningKeyID() SigningKeyID { return SigningKeyID{uuid.New()} }
func ParseSigningKeyID(s string) (SigningKeyID, error) {
	v, err := uuid.Parse(s)
	return SigningKeyID{v}, err
}
func (id SigningKeyID) IsZero() bool                 { return id.UUID == uuid.Nil }
func (id *SigningKeyID) Scan(src any) error          { return scanUUID(&id.UUID, src) }
func (id SigningKeyID) Value() (driver.Value, error) { return id.UUID.String(), nil }
