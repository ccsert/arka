package httpapi

import (
	"encoding/base64"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/scanner/wire"
	"github.com/ccsert/arka/pkg/api"
	"time"
)

func mapSecurityPolicy(v domain.SecurityPolicy) api.SecurityPolicy {
	driver, execution := v.ScannerDriver, "local"
	if driver == wire.SidecarDriver {
		driver, execution = "grype", "sidecar"
	}
	mode := v.LicensePolicy.Mode
	if mode == "" {
		mode = domain.LicenseOff
	}
	return api.SecurityPolicy{
		ID:                      securityID(v.ID),
		RepoID:                  v.RepoID.String(),
		ScanOnPublish:           v.ScanOnPublish,
		QuarantineEnabled:       v.QuarantineEnabled,
		BlockSeverity:           string(v.BlockSeverity),
		BlockUnscanned:          v.BlockUnscanned,
		RequireSignature:        v.RequireSignature,
		ScannerDriver:           driver,
		ScannerExecution:        execution,
		PolicyRevision:          v.PolicyRevision,
		GroupScanReuse:          v.GroupScanReuse,
		IgnoredVulnerabilityIDs: append([]string{}, v.IgnoredVulnerabilityIDs...),
		LicensePolicyMode:       string(mode),
		AllowedLicenses:         append([]string{}, v.LicensePolicy.Allowed...),
		DeniedLicenses:          append([]string{}, v.LicensePolicy.Denied...),
		BlockUnknownLicense:     v.LicensePolicy.BlockUnknown,
		LicenseExemptions: mapSecurityItems(v.LicensePolicy.Exemptions, func(rule domain.LicenseExemption) api.LicenseExemption {
			return api.LicenseExemption{CreatedBy: rule.CreatedBy, LicenseExemptionInput: api.LicenseExemptionInput{
				PURL: rule.PURL, PackageName: rule.PackageName, AssetPath: rule.AssetPath,
				LicenseExpression: rule.LicenseExpression, Reason: rule.Reason, ExpiresAt: rule.ExpiresAt}}
		}),
		CreatedAt: optionalSecurityTime(v.CreatedAt),
		UpdatedAt: optionalSecurityTime(v.UpdatedAt),
	}
}
func mapVulnerabilityFinding(v domain.VulnerabilityFinding) api.VulnerabilityFinding {
	return api.VulnerabilityFinding{
		ID:               v.ID,
		Severity:         string(v.Severity),
		Package:          v.Package,
		InstalledVersion: v.InstalledVersion,
		FixedVersion:     v.FixedVersion,
		Title:            v.Title,
		URL:              v.URL,
	}
}
func mapVulnerabilityScan(v domain.VulnerabilityScan) api.VulnerabilityScan {
	return api.VulnerabilityScan{
		ID:                   v.ID.String(),
		RepoID:               v.RepoID.String(),
		AssetID:              optionalSecurityID(v.AssetID),
		AssetPath:            v.AssetPath,
		SHA256:               v.SHA256,
		Scanner:              v.Scanner,
		Status:               v.Status,
		CriticalCount:        v.CriticalCount,
		HighCount:            v.HighCount,
		MediumCount:          v.MediumCount,
		LowCount:             v.LowCount,
		UnknownCount:         v.UnknownCount,
		Findings:             mapSecurityItems(v.Findings, mapVulnerabilityFinding),
		ErrorMessage:         v.ErrorMessage,
		PolicyRevision:       v.PolicyRevision,
		ScannerEngine:        v.ScannerEngine,
		ScannerEngineVersion: v.ScannerEngineVersion,
		ScannerDBVersion:     v.ScannerDBVersion,
		Reused:               v.Reused,
		ScannedAt:            v.ScannedAt,
		CreatedAt:            v.CreatedAt,
		UpdatedAt:            v.UpdatedAt,
	}
}
func mapQuarantineAllowlist(v domain.QuarantineAllowlist) api.QuarantineAllowlist {
	return api.QuarantineAllowlist{
		ID:        v.ID.String(),
		RepoID:    v.RepoID.String(),
		CVEID:     v.CVEID,
		AssetPath: v.AssetPath,
		SHA256:    v.SHA256,
		Reason:    v.Reason,
		CreatedBy: v.CreatedBy,
		ExpiresAt: v.ExpiresAt,
		CreatedAt: v.CreatedAt,
	}
}
func mapAssetSBOM(v domain.AssetSBOM) api.AssetSBOM {
	return api.AssetSBOM{
		ID:             v.ID.String(),
		RepoID:         v.RepoID.String(),
		AssetID:        optionalSecurityID(v.AssetID),
		AssetPath:      v.AssetPath,
		SHA256:         v.SHA256,
		Format:         v.Format,
		SpecVersion:    v.SpecVersion,
		ComponentCount: v.ComponentCount,
		Document:       v.Document,
		UploadedBy:     v.UploadedBy,
		CreatedAt:      v.CreatedAt,
		UpdatedAt:      v.UpdatedAt,
	}
}
func mapAssetSignature(v domain.AssetSignature) api.AssetSignature {
	return api.AssetSignature{
		ID:            v.ID.String(),
		RepoID:        v.RepoID.String(),
		AssetID:       optionalSecurityID(v.AssetID),
		AssetPath:     v.AssetPath,
		SHA256:        v.SHA256,
		Scheme:        v.Scheme,
		KeyID:         v.KeyID,
		PublicKeyPEM:  v.PublicKeyPEM,
		Signature:     v.Signature,
		TrustedBy:     v.TrustedBy,
		PayloadBase64: base64.StdEncoding.EncodeToString(v.PayloadRaw),
		Payload:       v.Payload,
		Verified:      v.Verified,
		VerifiedAt:    v.VerifiedAt,
		VerifyError:   v.VerifyError,
		CreatedBy:     v.CreatedBy,
		CreatedAt:     v.CreatedAt,
	}
}
func mapSigningKey(v domain.SigningKey) api.SigningKey {
	return api.SigningKey{
		ID:               v.ID.String(),
		Name:             v.Name,
		RepoID:           optionalSecurityID(v.RepoID),
		Algorithm:        v.Algorithm,
		Fingerprint:      v.Fingerprint,
		KeyID:            v.KeyID,
		PublicKeyArmored: v.PublicKeyArmored,
		HasPrivateKey:    v.PrivateKeyPEM != "",
		Enabled:          v.Enabled,
		CreatedAt:        v.CreatedAt,
		UpdatedAt:        v.UpdatedAt,
	}
}
func mapSigningPublicKey(v domain.SigningKey) api.SigningPublicKey {
	return api.SigningPublicKey{
		ID:               v.ID.String(),
		Algorithm:        v.Algorithm,
		Fingerprint:      v.Fingerprint,
		KeyID:            v.KeyID,
		PublicKeyArmored: v.PublicKeyArmored,
	}
}

func mapSecurityItems[T, U any](items []T, convert func(T) U) []U {
	out := make([]U, 0, len(items))
	for _, item := range items {
		out = append(out, convert(item))
	}
	return out
}

func securityID[T interface {
	IsZero() bool
	String() string
}](id T) string {
	if id.IsZero() {
		return ""
	}
	return id.String()
}
func optionalSecurityID[T interface {
	IsZero() bool
	String() string
}](id *T) string {
	if id == nil {
		return ""
	}
	return securityID(*id)
}
func optionalSecurityTime(v time.Time) *time.Time {
	if v.IsZero() {
		return nil
	}
	return &v
}
