package httpapi

import (
	"cmp"
	"context"
	"net/http"
	"path"
	"slices"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/security"
	"github.com/ccsert/arka/internal/security/license"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

func (s *Server) registerLicenseRoutes() {
	huma.Register(s.humaAPI, securityOp("updateRepositoryLicensePolicy", http.MethodPut,
		repositorySecurityPath+"/license-policy", "Update repository license policy fields", 200),
		func(ctx context.Context, in *securityRepoBody[api.LicensePolicyInput]) (*securityBody[api.SecurityPolicy], error) {
			repo, err := s.securityRepository(ctx, in.ID, domain.PermAdmin, "", false)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			v, err := s.security.UpdateSecurityPolicy(ctx, repo.ID, func(current domain.SecurityPolicy) (domain.SecurityPolicy, error) {
				if current.ID.IsZero() {
					current = security.DefaultPolicy(repo.ID)
					current.ID = domain.NewSecurityPolicyID()
				}
				return updateLicensePolicy(current, in.Body, auth.PrincipalFrom(ctx).Username)
			})
			return securityResponse(ctx, v, err, mapSecurityPolicy)
		})
	huma.Register(s.humaAPI, securityOp("getRepositoryLicenseCompliance", http.MethodGet,
		repositorySecurityPath+"/license-compliance", "Get repository license compliance and current violations", 200), s.getRepositoryLicenseCompliance)
}

func updateLicensePolicy(policy domain.SecurityPolicy, in api.LicensePolicyInput, actor string) (domain.SecurityPolicy, error) {
	v := policy.LicensePolicy
	if in.LicensePolicyMode != "" {
		v.Mode = domain.LicensePolicyMode(in.LicensePolicyMode)
		if v.Mode != domain.LicenseOff && v.Mode != domain.LicenseAudit && v.Mode != domain.LicenseEnforce {
			return policy, domain.InvalidInput("invalid licensePolicyMode")
		}
	}
	if in.BlockUnknownLicense != nil {
		v.BlockUnknown = *in.BlockUnknownLicense
	}
	var err error
	if in.AllowedLicenses != nil {
		v.Allowed, err = normalizeLicenseTerms(*in.AllowedLicenses, "allowedLicenses")
		if err != nil {
			return policy, err
		}
	}
	if in.DeniedLicenses != nil {
		v.Denied, err = normalizeLicenseTerms(*in.DeniedLicenses, "deniedLicenses")
		if err != nil {
			return policy, err
		}
	}
	if in.LicenseExemptions != nil {
		v.Exemptions, err = normalizeLicenseExemptions(*in.LicenseExemptions, v.Exemptions, actor)
		if err != nil {
			return policy, err
		}
	}
	policy.LicensePolicy = v
	return policy, nil
}

func normalizeLicenseTerms(entries []string, field string) ([]string, error) {
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		normalized, err := license.NormalizeTerm(entry)
		if err != nil {
			return nil, domain.InvalidInput(field + " must contain SPDX identifiers or WITH terms")
		}
		out = append(out, normalized)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

func normalizeLicenseExemptions(entries []api.LicenseExemptionInput, current []domain.LicenseExemption, actor string) ([]domain.LicenseExemption, error) {
	out := make([]domain.LicenseExemption, 0, len(entries))
	for _, entry := range entries {
		v := domain.LicenseExemption{PURL: strings.TrimSpace(entry.PURL), PackageName: strings.TrimSpace(entry.PackageName),
			AssetPath: strings.TrimSpace(entry.AssetPath), Reason: strings.TrimSpace(entry.Reason), ExpiresAt: entry.ExpiresAt.UTC(), CreatedBy: actor}
		if v.PURL == "" && v.PackageName == "" && v.AssetPath == "" {
			return nil, domain.InvalidInput("license exemption requires a purl, packageName or assetPath")
		}
		if v.PURL != "" && (!strings.HasPrefix(v.PURL, "pkg:") || strings.ContainsAny(v.PURL, " \t\r\n")) {
			return nil, domain.InvalidInput("license exemption purl must be a package URL")
		}
		if v.AssetPath != "" && (v.AssetPath == "." || v.AssetPath == ".." || strings.HasPrefix(v.AssetPath, "../") ||
			strings.HasPrefix(v.AssetPath, "/") || path.Clean(v.AssetPath) != v.AssetPath || strings.ContainsAny(v.AssetPath, "\\\x00")) {
			return nil, domain.InvalidInput("license exemption assetPath must be an exact repository-relative asset path")
		}
		if v.Reason == "" || v.ExpiresAt.IsZero() {
			return nil, domain.InvalidInput("license exemption requires a reason and expiresAt")
		}
		if entry.LicenseExpression != "" {
			var err error
			v.LicenseExpression, err = license.Normalize(entry.LicenseExpression)
			if err != nil {
				return nil, domain.InvalidInput("license exemption has an invalid SPDX licenseExpression")
			}
		}
		if index := slices.IndexFunc(current, func(prior domain.LicenseExemption) bool { return compareLicenseExemptions(prior, v) == 0 }); index >= 0 {
			v.CreatedBy = current[index].CreatedBy
		}
		out = append(out, v)
	}
	slices.SortFunc(out, compareLicenseExemptions)
	return slices.CompactFunc(out, func(a, b domain.LicenseExemption) bool { return compareLicenseExemptions(a, b) == 0 }), nil
}

func compareLicenseExemptions(a, b domain.LicenseExemption) int {
	return cmp.Or(cmp.Compare(a.PURL, b.PURL), cmp.Compare(a.PackageName, b.PackageName), cmp.Compare(a.AssetPath, b.AssetPath),
		cmp.Compare(a.LicenseExpression, b.LicenseExpression), cmp.Compare(a.Reason, b.Reason), a.ExpiresAt.Compare(b.ExpiresAt))
}

func mapLicenseAssessment(v domain.LicenseAssessment) api.AssetLicenseAssessment {
	return api.AssetLicenseAssessment{Mode: string(v.Mode), Outcome: string(v.Outcome), HasEvidence: v.HasEvidence,
		LicenseExpressions: append([]string{}, v.Evidence.Expressions...), ComponentCount: v.Evidence.ComponentCount,
		Components:            mapSecurityItems(v.Evidence.Components, func(row domain.ComponentLicense) api.ComponentLicense { return api.ComponentLicense(row) }),
		UnknownComponentCount: v.Evidence.UnknownComponentCount,
		UnknownRate:           ratio(int64(v.Evidence.UnknownComponentCount), int64(v.Evidence.ComponentCount)),
		Violations:            mapSecurityItems(v.Violations, spi.MapLicenseViolation)}
}

func ratio(count, total int64) float64 {
	if total == 0 {
		return 0
	}
	return float64(count) / float64(total)
}
