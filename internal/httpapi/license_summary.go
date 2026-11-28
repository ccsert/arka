package httpapi

import (
	"context"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/security"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/pkg/api"
)

func (s *Server) getRepositoryLicenseCompliance(ctx context.Context, in *api.LicenseComplianceInput) (*securityBody[api.RepositoryLicenseCompliance], error) {
	p := auth.PrincipalFrom(ctx)
	if !p.Authenticated {
		return nil, toAPIError(ctx, domain.Unauthorized("authentication required"))
	}
	repo, err := s.securityRepository(ctx, in.ID, domain.PermRead, "", true)
	if err != nil {
		return nil, toAPIError(ctx, err)
	}
	if s.securityService == nil {
		return nil, toAPIError(ctx, domain.StorageError("security service unavailable", nil))
	}
	summary, err := s.securityService.RepositoryLicenseSummary(ctx, repo, security.LicenseSummaryQuery{
		Limit: in.Limit, Offset: in.Offset, Top: in.Top, Outcome: in.Outcome,
		WalkAssets: func(ctx context.Context, visit func(domain.Asset) error) error {
			return s.walkLicenseAssets(ctx, repo, p, visit)
		},
	})
	return securityResponse(ctx, summary, err, mapLicenseSummary)
}

func (s *Server) walkLicenseAssets(ctx context.Context, repo domain.Repository, p domain.Principal, visit func(domain.Asset) error) error {
	members := []domain.Repository{repo}
	var seen map[domain.AssetID]bool
	if repo.Type == domain.RepoTypeGroup {
		var err error
		discovery := auth.WithResourceScope(ctx, auth.ResourceScope{RepoDiscoveryOnly: true})
		members, err = s.kernel.ResolveGroupMembers(discovery, repo, p)
		if err != nil {
			return err
		}
		seen = make(map[domain.AssetID]bool)
	}
	for _, member := range members {
		access, err := s.kernel.Auth().RepositoryAccess(ctx, p, member, domain.PermRead)
		if err != nil {
			return err
		}
		err = s.kernel.WalkRepositoryAssets(ctx, member.ID, "", func(a domain.Asset) error {
			if seen[a.ID] || !access(s.kernel.AssetScope(member, a.Path, nil)) {
				return nil
			}
			if seen != nil {
				seen[a.ID] = true
			}
			return visit(a)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func mapLicenseSummary(v domain.RepositoryLicenseSummary) api.RepositoryLicenseCompliance {
	return api.RepositoryLicenseCompliance{RepoID: v.RepoID.String(), PolicyRevision: v.PolicyRevision, Mode: string(v.Mode),
		AssetCount: v.AssetCount, ScannedAssetCount: v.ScannedAssetCount, UnknownAssetCount: v.UnknownAssetCount,
		UnknownRate: ratio(v.UnknownAssetCount, v.AssetCount), AuditViolationCount: v.AuditViolationCount,
		BlockedCount: v.BlockedCount, ExemptedCount: v.ExemptedCount, Total: v.Total,
		LicenseDistribution: mapSecurityItems(v.Distribution, func(d domain.LicenseDistribution) api.LicenseDistribution {
			return api.LicenseDistribution{LicenseExpression: d.Expression, AssetCount: d.Assets}
		}),
		Items: mapSecurityItems(v.Items, func(row domain.AssetLicenseViolation) api.RepositoryLicenseViolation {
			return api.RepositoryLicenseViolation{AssetID: row.Asset.ID.String(), SourceRepoID: row.Asset.RepoID.String(),
				AssetPath: row.Asset.Path, SHA256: row.Asset.SHA256, Outcome: string(row.Assessment.Outcome),
				LicenseExpressions: append([]string{}, row.Assessment.Evidence.Expressions...),
				Violations:         mapSecurityItems(row.Assessment.Violations, spi.MapLicenseViolation)}
		})}
}
