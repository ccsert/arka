package postgres

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/scanner/wire"
	"github.com/ccsert/arka/internal/security/license"
	"github.com/ccsert/arka/internal/spi"
	"github.com/jackc/pgx/v5"
)

var _ spi.LicenseEvidenceStore = (*Store)(nil)

func saveLicenseEvidence(ctx context.Context, tx pgx.Tx, v domain.ScannerEvidence) error {
	evidence, err := license.ExtractSBOM(v.CycloneDX, v.SPDX)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO scanner_asset_licenses
 (sha256, input_profile, engine_version, database_version, evidence)
 VALUES ($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`,
		v.SHA256, v.InputProfile, v.EngineVersion, v.DBVersion, evidence)
	return err
}

// Mixed-version replicas may have inserted scanner evidence during rollout.
// Repair it at scan completion, with no raw document reads during downloads.
func completeMissingLicenseEvidence(ctx context.Context, tx pgx.Tx, v domain.ScannerEvidence) error {
	err := tx.QueryRow(ctx, `
 SELECT e.cyclonedx, e.spdx FROM scanner_artifact_evidence e
 LEFT JOIN scanner_asset_licenses l USING (sha256, input_profile, engine_version, database_version)
 WHERE e.sha256=$1 AND e.input_profile=$2 AND e.engine_version=$3 AND e.database_version=$4 AND l.sha256 IS NULL`,
		v.SHA256, v.InputProfile, v.EngineVersion, v.DBVersion).Scan(&v.CycloneDX, &v.SPDX)
	if err == pgx.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	return saveLicenseEvidence(ctx, tx, v)
}

// Run once under the migration transaction and advisory lock. Each fetch only
// materializes one pair of existing SBOMs on the application side.
func backfillLicenseEvidence(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `LOCK TABLE scanner_artifact_evidence IN SHARE MODE;
 DECLARE license_backfill NO SCROLL CURSOR FOR
 SELECT sha256,input_profile,engine_version,database_version,cyclonedx,spdx
 FROM scanner_artifact_evidence`)
	if err != nil {
		return err
	}
	for {
		var v domain.ScannerEvidence
		err := tx.QueryRow(ctx, "FETCH NEXT FROM license_backfill").Scan(&v.SHA256, &v.InputProfile, &v.EngineVersion, &v.DBVersion, &v.CycloneDX, &v.SPDX)
		if err == pgx.ErrNoRows {
			return nil
		}
		if err != nil {
			return err
		}
		if err := saveLicenseEvidence(ctx, tx, v); err != nil {
			return err
		}
	}
}

// Load only the normalized snapshot referenced by the current digest's most
// recent completed sidecar scan. Group reuse may select shared raw evidence.
func (s *Store) ReadLicenseEvidence(ctx context.Context, assets []domain.Asset, shared bool) ([]*domain.LicenseEvidence, error) {
	if evidence := s.metadataEvidence(ctx); evidence != nil {
		index := 0
		if shared {
			index = 1
		}
		if cached := evidence.licenses[index]; cached != nil {
			out := make([]*domain.LicenseEvidence, len(assets))
			for i, a := range assets {
				out[i] = cached[evidenceAsset{a.RepoID, a.Path, a.SHA256}]
			}
			return out, nil
		}
	}
	repos := make([]domain.RepoID, 0, len(assets))
	paths, digests, profiles := make([]string, 0, len(assets)), make([]string, 0, len(assets)), make([]string, 0, len(assets))
	for _, a := range assets {
		repos = append(repos, a.RepoID)
		paths, digests, profiles = append(paths, a.Path), append(digests, a.SHA256), append(profiles, wire.InputProfile(a.Path))
	}
	rows, err := s.readQueries(ctx).Query(ctx, `
 SELECT a.position, COALESCE(shared.evidence, own.evidence)
 FROM unnest($1::uuid[], $2::text[], $3::text[], $4::text[]) WITH ORDINALITY
     AS a(repo_id, path, sha256, profile, position)
 LEFT JOIN LATERAL (
     SELECT engine_version, database_version FROM scanner_artifact_evidence e
     WHERE $5 AND e.sha256 = a.sha256 AND e.input_profile = a.profile
     ORDER BY database_built_at DESC, created_at DESC, engine_version DESC, database_version DESC LIMIT 1
 ) shared_key ON true
 LEFT JOIN scanner_asset_licenses shared ON shared.sha256 = a.sha256 AND shared.input_profile = a.profile
     AND shared.engine_version = shared_key.engine_version AND shared.database_version = shared_key.database_version
 LEFT JOIN LATERAL (
     SELECT scanner_input_profile, scanner_engine_version, scanner_db_version FROM vulnerability_scans v
     WHERE shared.evidence IS NULL AND v.repo_id = a.repo_id AND v.asset_path = a.path AND v.sha256 = a.sha256
         AND v.scanner = 'sidecar' AND v.status = 'completed'
     ORDER BY scanned_at DESC, created_at DESC, id DESC LIMIT 1
 ) own_key ON true
 LEFT JOIN scanner_asset_licenses own ON own.sha256 = a.sha256 AND own.input_profile = own_key.scanner_input_profile
     AND own.engine_version = own_key.scanner_engine_version AND own.database_version = own_key.scanner_db_version`,
		repos, paths, digests, profiles, shared)
	if err != nil {
		return nil, securityRowError("read scanner license evidence", err)
	}
	defer rows.Close()
	out := make([]*domain.LicenseEvidence, len(assets))
	for rows.Next() {
		var position int
		var evidence *domain.LicenseEvidence
		if err := rows.Scan(&position, &evidence); err != nil {
			return nil, securityRowError("decode scanner license evidence", err)
		}
		out[position-1] = evidence
	}
	return out, securityRowError("read scanner license evidence", rows.Err())
}
