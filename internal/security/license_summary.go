package security

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/security/license"
)

type LicenseSummaryQuery struct {
	Limit, Offset, Top int
	WalkAssets         func(context.Context, func(domain.Asset) error) error
}

func (s *Service) RepositoryLicenseSummary(ctx context.Context, repo domain.Repository, query LicenseSummaryQuery) (domain.RepositoryLicenseSummary, error) {
	out := domain.RepositoryLicenseSummary{RepoID: repo.ID}
	err := s.withDownloadSnapshot(ctx, func(ctx context.Context) error {
		policy, err := s.Policy(ctx, repo.ID)
		if err != nil {
			return err
		}
		compiled := license.Compile(policy.LicensePolicy)
		out.Mode, out.PolicyRevision = compiled.Mode, policy.PolicyRevision
		now := time.Now()
		distribution := make(map[string]int64)
		batch := make([]domain.Asset, 0, 100)
		consume := func() error {
			if len(batch) == 0 {
				return nil
			}
			evidence, err := s.readLicenseEvidence(ctx, batch, repo.Type == domain.RepoTypeGroup && policy.GroupScanReuse)
			if err != nil {
				return err
			}
			for index, asset := range batch {
				v := compiled.Evaluate(evidence[index], asset.Path, now)
				out.AssetCount++
				if v.HasEvidence {
					out.ScannedAssetCount++
				}
				if !v.HasEvidence || v.Evidence.ComponentCount == 0 || v.Evidence.UnknownComponentCount != 0 {
					out.UnknownAssetCount++
				}
				for _, expression := range v.Evidence.Expressions {
					distribution[expression]++
				}
				switch v.Outcome {
				case domain.LicenseExempted:
					out.ExemptedCount++
					continue
				case domain.LicenseAuditViolation:
					out.AuditViolationCount++
				case domain.LicenseBlocked:
					out.BlockedCount++
				default:
					continue
				}
				if out.Total >= int64(query.Offset) && len(out.Items) < query.Limit {
					v.Evidence = domain.LicenseEvidence{} // Only violations are returned in the summary list.
					out.Items = append(out.Items, domain.AssetLicenseViolation{Asset: asset, Assessment: v})
				}
				out.Total++
			}
			batch = batch[:0]
			return nil
		}
		if err := query.WalkAssets(ctx, func(asset domain.Asset) error {
			batch = append(batch, asset)
			if len(batch) == cap(batch) {
				return consume()
			}
			return nil
		}); err != nil {
			return err
		}
		if err := consume(); err != nil {
			return err
		}

		for expression, count := range distribution {
			out.Distribution = append(out.Distribution, domain.LicenseDistribution{Expression: expression, Assets: count})
		}
		slices.SortFunc(out.Distribution, func(a, b domain.LicenseDistribution) int {
			return cmp.Or(cmp.Compare(b.Assets, a.Assets), cmp.Compare(a.Expression, b.Expression))
		})
		if query.Top < len(out.Distribution) {
			out.Distribution = out.Distribution[:query.Top]
		}
		return nil
	})
	return out, err
}
