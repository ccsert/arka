package postgres

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
)

func (s *Store) ReadAssetSecuritySummary(ctx context.Context, asset domain.Asset) (domain.AssetSecuritySummary, error) {
	var summary domain.AssetSecuritySummary
	err := s.readQueries(ctx).QueryRow(ctx, `
		WITH latest AS (
			SELECT status, critical_count, high_count, medium_count, low_count
			FROM vulnerability_scans
			WHERE repo_id = $1 AND asset_path = $2 AND sha256 = $3
			ORDER BY created_at DESC, id DESC LIMIT 1
		)
		SELECT COALESCE(latest.status, 'unscanned'), COALESCE(latest.critical_count, 0),
			COALESCE(latest.high_count, 0), COALESCE(latest.medium_count, 0), COALESCE(latest.low_count, 0),
			CASE WHEN EXISTS (
				SELECT 1 FROM vulnerability_scans WHERE repo_id = $1 AND asset_path = $2 AND sha256 = $3
				AND scanner = 'sidecar' AND status = 'completed' AND scanner_db_version <> ''
			) THEN 2 ELSE (SELECT COUNT(*) FROM asset_sboms WHERE repo_id = $1 AND asset_path = $2 AND sha256 = $3) END,
			(SELECT COUNT(*) FROM asset_signatures WHERE repo_id = $1 AND asset_path = $2 AND sha256 = $3 AND verified)
		FROM (SELECT 1) AS seed LEFT JOIN latest ON TRUE
	`, asset.RepoID, asset.Path, asset.SHA256).Scan(
		&summary.LatestScanStatus, &summary.CriticalCount, &summary.HighCount, &summary.MediumCount,
		&summary.LowCount, &summary.SBOMCount, &summary.VerifiedSignatures,
	)
	return summary, securityRowError("read asset security summary", err)
}
