package domain

import (
	"net/http"
	"time"
)

type LicensePolicyMode string

const (
	LicenseOff     LicensePolicyMode = "off"
	LicenseAudit   LicensePolicyMode = "audit"
	LicenseEnforce LicensePolicyMode = "enforce"
)

type LicensePolicy struct {
	Mode            LicensePolicyMode
	Allowed, Denied []string
	BlockUnknown    bool
	Exemptions      []LicenseExemption
}

type LicenseExemption struct {
	PURL, PackageName, AssetPath, LicenseExpression, Reason, CreatedBy string
	ExpiresAt                                                          time.Time
}

type ComponentLicense struct {
	ComponentName, ComponentVersion, PURL string
	RawExpression, NormalizedExpression   string
	IsUnknown                             bool
}

type LicenseEvidence struct {
	Expressions                           []string
	Components                            []ComponentLicense
	ComponentCount, UnknownComponentCount int
}

type LicenseViolation struct {
	ComponentName, ComponentVersion, PURL, LicenseExpression, Reason string
	Exempted                                                         bool
}

type LicenseDownloadFailure struct {
	RepoID     RepoID
	Mode       LicensePolicyMode
	Violations []LicenseViolation
}

func LicenseDownloadBlocked(v LicenseAssessment, repoID RepoID) *Error {
	return &Error{Code: ErrCodeQuarantined, Status: http.StatusForbidden, Message: "download blocked by repository license policy",
		LicensePolicy: &LicenseDownloadFailure{RepoID: repoID, Mode: v.Mode, Violations: v.Violations}}
}

type LicenseOutcome string

const (
	LicensePass           LicenseOutcome = "pass"
	LicenseAuditViolation LicenseOutcome = "audit_violation"
	LicenseBlocked        LicenseOutcome = "blocked"
	LicenseExempted       LicenseOutcome = "exempted"
	LicenseUnknown        LicenseOutcome = "unknown"
)

type LicenseAssessment struct {
	Evidence    LicenseEvidence
	HasEvidence bool
	Mode        LicensePolicyMode
	Outcome     LicenseOutcome
	Violations  []LicenseViolation
}

type AssetLicenseViolation struct {
	Asset      Asset
	Assessment LicenseAssessment
}

type LicenseDistribution struct {
	Expression string
	Assets     int64
}

type RepositoryLicenseSummary struct {
	RepoID                                                                                             RepoID
	PolicyRevision                                                                                     int64
	Mode                                                                                               LicensePolicyMode
	AssetCount, ScannedAssetCount, UnknownAssetCount, AuditViolationCount, BlockedCount, ExemptedCount int64
	Distribution                                                                                       []LicenseDistribution
	Items                                                                                              []AssetLicenseViolation
	Total                                                                                              int64
}
