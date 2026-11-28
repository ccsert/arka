package api

import "time"

type LicensePolicyInput struct {
	LicensePolicyMode   string                   `json:"licensePolicyMode,omitempty" enum:"off,audit,enforce" doc:"Omit to retain the current mode"`
	AllowedLicenses     *[]string                `json:"allowedLicenses,omitempty" maxItems:"200" doc:"SPDX identifiers or WITH terms. An empty array disables the allowlist"`
	DeniedLicenses      *[]string                `json:"deniedLicenses,omitempty" maxItems:"200" doc:"SPDX identifiers or WITH terms. An empty array clears the denylist"`
	BlockUnknownLicense *bool                    `json:"blockUnknownLicense,omitempty" doc:"Treat missing or invalid trusted SBOM license evidence as a violation"`
	LicenseExemptions   *[]LicenseExemptionInput `json:"licenseExemptions,omitempty" maxItems:"200" doc:"Replace exemptions. An empty array clears them. Omit to retain existing exemptions"`
}

type LicenseExemptionInput struct {
	PURL              string    `json:"purl,omitempty" maxLength:"4096" doc:"Exact package URL"`
	PackageName       string    `json:"packageName,omitempty" maxLength:"1024" doc:"Exact component name"`
	AssetPath         string    `json:"assetPath,omitempty" maxLength:"4096" doc:"Exact repository-relative asset path"`
	LicenseExpression string    `json:"licenseExpression,omitempty" maxLength:"4096" doc:"Optional exact normalized SPDX expression. At least one asset or component selector is required"`
	Reason            string    `json:"reason" minLength:"1" maxLength:"2048"`
	ExpiresAt         time.Time `json:"expiresAt"`
}

type LicenseExemption struct {
	LicenseExemptionInput
	CreatedBy string `json:"createdBy" doc:"Actor that created this exemption"`
}

type ComponentLicense struct {
	ComponentName        string `json:"componentName"`
	ComponentVersion     string `json:"componentVersion"`
	PURL                 string `json:"purl"`
	RawExpression        string `json:"rawExpression"`
	NormalizedExpression string `json:"normalizedExpression"`
	IsUnknown            bool   `json:"isUnknown"`
}

type LicenseViolation struct {
	ComponentName     string `json:"componentName"`
	ComponentVersion  string `json:"componentVersion"`
	PURL              string `json:"purl"`
	LicenseExpression string `json:"licenseExpression"`
	Reason            string `json:"reason" enum:"denied_license,license_not_allowed,unknown_license"`
	Exempted          bool   `json:"exempted"`
}

type AssetLicenseAssessment struct {
	Mode                  string             `json:"mode" enum:"off,audit,enforce"`
	Outcome               string             `json:"outcome" enum:"pass,audit_violation,blocked,exempted,unknown"`
	HasEvidence           bool               `json:"hasEvidence" doc:"A current digest-bound scanner SBOM exists"`
	LicenseExpressions    []string           `json:"licenseExpressions" doc:"Distinct normalized component expressions"`
	Components            []ComponentLicense `json:"components"`
	ComponentCount        int                `json:"componentCount"`
	UnknownComponentCount int                `json:"unknownComponentCount"`
	UnknownRate           float64            `json:"unknownRate" doc:"Fraction of unique components with unknown licenses, from 0 to 1. Zero when no components were identified"`
	Violations            []LicenseViolation `json:"violations"`
}

type LicenseComplianceInput struct {
	ID      string `path:"id" format:"uuid"`
	Limit   int    `query:"limit" default:"50" minimum:"1" maximum:"200"`
	Offset  int    `query:"offset" default:"0" minimum:"0"`
	Top     int    `query:"top" default:"10" minimum:"1" maximum:"100" doc:"Maximum number of normalized expressions to return in the distribution"`
	Outcome string `query:"outcome" enum:"violations,attention,all,pass,audit_violation,blocked,exempted,unknown" default:"violations" doc:"Filter paginated assets. Attention includes every outcome except pass. Counts and distribution always cover the entire repository."`
}

type RepositoryLicenseCompliance struct {
	RepoID              string                       `json:"repoId" format:"uuid"`
	PolicyRevision      int64                        `json:"policyRevision"`
	Mode                string                       `json:"mode" enum:"off,audit,enforce"`
	AssetCount          int64                        `json:"assetCount"`
	ScannedAssetCount   int64                        `json:"scannedAssetCount" doc:"Assets with current digest-bound scanner SBOM evidence"`
	UnknownAssetCount   int64                        `json:"unknownAssetCount" doc:"Assets with missing evidence, empty inventories, or at least one unknown component license"`
	UnknownRate         float64                      `json:"unknownRate" doc:"Fraction of assets with unknown license evidence, from 0 to 1"`
	AuditViolationCount int64                        `json:"auditViolationCount"`
	BlockedCount        int64                        `json:"blockedCount"`
	ExemptedCount       int64                        `json:"exemptedCount"`
	LicenseDistribution []LicenseDistribution        `json:"licenseDistribution"`
	Items               []RepositoryLicenseViolation `json:"items"`
	Total               int64                        `json:"total" doc:"Total assets matching the outcome filter"`
}

type LicenseDistribution struct {
	LicenseExpression string `json:"licenseExpression"`
	AssetCount        int64  `json:"assetCount"`
}

type RepositoryLicenseViolation struct {
	AssetID            string             `json:"assetId" format:"uuid"`
	SourceRepoID       string             `json:"sourceRepoId" format:"uuid"`
	AssetPath          string             `json:"assetPath"`
	SHA256             string             `json:"sha256"`
	Outcome            string             `json:"outcome" enum:"pass,audit_violation,blocked,exempted,unknown"`
	LicenseExpressions []string           `json:"licenseExpressions" doc:"Distinct normalized expressions for this asset"`
	Violations         []LicenseViolation `json:"violations"`
}

type LicensePolicyProblem struct {
	RepoID     string             `json:"repoId" format:"uuid"`
	Mode       string             `json:"mode" enum:"enforce"`
	Violations []LicenseViolation `json:"violations"`
}
