package postgres

import (
	"context"
	"slices"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/scanner/wire"
)

type metadataEvidenceKey struct{}

type evidenceAsset struct {
	repo domain.RepoID
	path string
	sha  string
}

type metadataScan struct {
	scanner  string
	findings []domain.VulnerabilityFinding
}

type metadataEvidence struct {
	store      *Store
	repo       domain.RepoID
	policies   map[domain.RepoID]domain.SecurityPolicy
	allowlists map[domain.RepoID][]domain.QuarantineAllowlist
	signed     map[evidenceAsset]bool
	scans      map[evidenceAsset][]metadataScan
	shared     map[[2]string][]domain.VulnerabilityFinding
	licenses   [2]map[evidenceAsset]*domain.LicenseEvidence
}

func (s *Store) metadataEvidence(ctx context.Context) *metadataEvidence {
	e, _ := ctx.Value(metadataEvidenceKey{}).(*metadataEvidence)
	if e != nil && e.store == s {
		return e
	}
	return nil
}

// HasMetadataDownloadSnapshot reports that the policy dependencies were loaded
// in a single snapshot whose connection has already been released.
func (s *Store) HasMetadataDownloadSnapshot(ctx context.Context) bool {
	return s.metadataEvidence(ctx) != nil
}

// WithMetadataDownloadEvidence feeds the ordinary download guard using one
// read snapshot and set-based evidence queries. It keeps policy decisions and
// denial order in the same evaluator used for individual downloads.
func (s *Store) WithMetadataDownloadEvidence(ctx context.Context, repo domain.Repository, assets []domain.Asset, check func(context.Context) error) error {
	e := &metadataEvidence{store: s, repo: repo.ID, policies: make(map[domain.RepoID]domain.SecurityPolicy),
		allowlists: make(map[domain.RepoID][]domain.QuarantineAllowlist)}
	err := s.WithReadSnapshot(ctx, func(ctx context.Context) error {
		needScan, needSignature, reuse := false, false, false
		var licenses [2]bool
		chain := append(slices.Clone(repo.GroupAncestors), repo)
		for _, node := range chain {
			policy, err := s.GetSecurityPolicyByRepo(ctx, node.ID)
			if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
				return err
			}
			e.policies[node.ID] = policy
			if policy.QuarantineEnabled {
				rules, err := s.ListQuarantineAllowlists(ctx, node.ID)
				if err != nil {
					return err
				}
				e.allowlists[node.ID] = rules
				needScan = true
				needSignature = needSignature || policy.RequireSignature
			}
			// Load both variants when the chain can request shared evidence.
			reuse = reuse || policy.GroupScanReuse
			if mode := policy.LicensePolicy.Mode; mode != "" && mode != domain.LicenseOff {
				licenses[0] = true
			}
		}
		licenses[1] = licenses[0] && reuse
		return e.load(ctx, assets, needScan, needSignature, reuse, licenses)
	})
	if err != nil {
		return err
	}
	// CheckDownload publishes audit events synchronously. Give the evaluator
	// the prefetched evidence on the original context after releasing the pool.
	return check(context.WithValue(ctx, metadataEvidenceKey{}, e))
}

func (e *metadataEvidence) load(ctx context.Context, assets []domain.Asset, needScan, needSignature, reuse bool, licenses [2]bool) error {
	paths, digests, profiles := make([]string, len(assets)), make([]string, len(assets)), make([]string, len(assets))
	for i, asset := range assets {
		paths[i], digests[i], profiles[i] = asset.Path, asset.SHA256, wire.InputProfile(asset.Path)
	}
	if needScan || needSignature {
		rows, err := e.store.readQueries(ctx).Query(ctx, `
SELECT a.path, a.sha, COALESCE(v.scanner, ''), v.findings,
       CASE WHEN $5 THEN EXISTS (SELECT 1 `+trustedSignaturesFrom+`
            AND sig.repo_id=$1 AND sig.asset_path=a.path AND sig.sha256=a.sha) ELSE false END
FROM unnest($2::text[], $3::text[]) a(path, sha)
LEFT JOIN LATERAL (
    SELECT newest.* FROM (
        SELECT DISTINCT ON (scanner) scanner, findings, scanned_at, created_at, id
        FROM vulnerability_scans
        WHERE $4 AND repo_id=$1 AND asset_path=a.path AND sha256=a.sha AND status='completed'
        ORDER BY scanner, scanned_at DESC, created_at DESC, id DESC
    ) newest
    ORDER BY scanned_at DESC, created_at DESC, id DESC
) v ON true
ORDER BY a.path, a.sha, v.scanned_at DESC, v.created_at DESC, v.id DESC`, e.repo, paths, digests, needScan, needSignature)
		if err != nil {
			return securityRowError("read catalog download evidence", err)
		}
		defer rows.Close()
		e.signed = make(map[evidenceAsset]bool, len(assets))
		e.scans = make(map[evidenceAsset][]metadataScan, len(assets))
		for rows.Next() {
			key := evidenceAsset{repo: e.repo}
			var scan metadataScan
			var signed bool
			if err := rows.Scan(&key.path, &key.sha, &scan.scanner, &scan.findings, &signed); err != nil {
				return securityRowError("decode catalog download evidence", err)
			}
			e.signed[key] = signed
			if scan.scanner != "" {
				e.scans[key] = append(e.scans[key], scan)
			}
		}
		if err := rows.Err(); err != nil {
			return securityRowError("read catalog download evidence", err)
		}
	}
	if needScan && reuse {
		rows, err := e.store.readQueries(ctx).Query(ctx, `
SELECT a.sha, a.profile, v.findings
FROM (SELECT DISTINCT * FROM unnest($1::text[], $2::text[])) a(sha, profile)
JOIN LATERAL (
    SELECT findings FROM scanner_artifact_evidence
    WHERE sha256=a.sha AND input_profile=a.profile ORDER BY database_built_at DESC, created_at DESC LIMIT 1
) v ON true`, digests, profiles)
		if err != nil {
			return securityRowError("read catalog shared findings", err)
		}
		defer rows.Close()
		e.shared = make(map[[2]string][]domain.VulnerabilityFinding)
		for rows.Next() {
			var key [2]string
			var findings []domain.VulnerabilityFinding
			if err := rows.Scan(&key[0], &key[1], &findings); err != nil {
				return securityRowError("decode catalog shared findings", err)
			}
			e.shared[key] = findings
		}
		if err := rows.Err(); err != nil {
			return securityRowError("read catalog shared findings", err)
		}
	}
	for i, enabled := range licenses {
		if !enabled {
			continue
		}
		values, err := e.store.ReadLicenseEvidence(ctx, assets, i == 1)
		if err != nil {
			return err
		}
		e.licenses[i] = make(map[evidenceAsset]*domain.LicenseEvidence, len(assets))
		for j, asset := range assets {
			e.licenses[i][evidenceAsset{asset.RepoID, asset.Path, asset.SHA256}] = values[j]
		}
	}
	return nil
}
