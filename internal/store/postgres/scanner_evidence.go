package postgres

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

var _ spi.ScannerEvidenceStore = (*Store)(nil)

const scannerEvidenceColumns = "sha256,input_profile,scanner_engine,engine_version,database_version,database_built_at,findings,cyclonedx,spdx,created_at"

func getScannerEvidence(ctx context.Context, db rowQuerier, sha, profile, engine, version string) (v domain.ScannerEvidence, err error) {
	err = db.QueryRow(ctx, "SELECT "+scannerEvidenceColumns+`
 FROM scanner_artifact_evidence WHERE sha256=$1 AND input_profile=$2 AND engine_version=$3 AND database_version=$4`,
		sha, profile, engine, version).Scan(&v.SHA256, &v.InputProfile, &v.Engine, &v.EngineVersion, &v.DBVersion, &v.DBBuiltAt, &v.Findings, &v.CycloneDX, &v.SPDX, &v.CreatedAt)
	return v, securityRowError("read scanner evidence", err)
}

func (s *Store) GetScannerEvidence(ctx context.Context, sha, profile, engine, version string) (domain.ScannerEvidence, error) {
	return getScannerEvidence(ctx, s.readQueries(ctx), sha, profile, engine, version)
}

func (s *Store) GetScannerFindings(ctx context.Context, sha, profile string) ([]domain.VulnerabilityFinding, error) {
	var findings []domain.VulnerabilityFinding
	err := s.readQueries(ctx).QueryRow(ctx, `SELECT findings FROM scanner_artifact_evidence
 WHERE sha256=$1 AND input_profile=$2 ORDER BY database_built_at DESC, created_at DESC LIMIT 1`, sha, profile).Scan(&findings)
	return findings, securityRowError("read scanner findings", err)
}

func (s *Store) CompleteScannerScan(ctx context.Context, scan domain.VulnerabilityScan, v domain.ScannerEvidence) (domain.VulnerabilityScan, error) {
	worker, _ := spi.JobLeaseFromContext(ctx)
	if worker == "" || scan.AssetID == nil || scan.Scanner != "sidecar" || scan.Status != "completed" ||
		scan.SHA256 != v.SHA256 || scan.ScannerEngineVersion != v.EngineVersion ||
		scan.ScannerDBVersion != v.DBVersion || scan.ScannerInputProfile != v.InputProfile {
		return scan, domain.InvalidState("scanner evidence requires a matching leased sidecar scan")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return scan, securityRowError("begin scanner evidence completion", err)
	}
	defer tx.Rollback(ctx)
	if !scan.Reused {
		if v.Findings == nil {
			v.Findings = []domain.VulnerabilityFinding{}
		}
		_, err = tx.Exec(ctx, `INSERT INTO scanner_artifact_evidence
 (sha256,input_profile,scanner_engine,engine_version,database_version,database_built_at,findings,cyclonedx,spdx)
 VALUES ($1,$2,$3,$4,$5,$6,$7::jsonb,$8::jsonb,$9::jsonb)
 ON CONFLICT (sha256,input_profile,engine_version,database_version) DO NOTHING`,
			v.SHA256, v.InputProfile, v.Engine, v.EngineVersion, v.DBVersion, v.DBBuiltAt, v.Findings, v.CycloneDX, v.SPDX)
		if err != nil {
			return scan, securityRowError("save scanner evidence", err)
		}
	}
	saved, err := saveVulnerabilityScan(ctx, tx, scan)
	if err != nil {
		return scan, err
	}
	return saved, securityRowError("commit scanner evidence completion", tx.Commit(ctx))
}
