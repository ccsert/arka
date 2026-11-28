package security

import (
	"context"
	"errors"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/scanner/wire"
	"github.com/ccsert/arka/internal/spi"
)

func (s *Service) ScannerStatus(ctx context.Context) (configured, connected bool, status wire.Status) {
	if s.sidecar == nil {
		return false, false, status
	}
	status, err := s.sidecar.Status(ctx)
	if err != nil {
		status.Reason = "scanner endpoint or authentication unavailable"
	}
	return true, err == nil, status
}

func (s *Service) scanSidecar(ctx context.Context, p spi.ScanJobPayload, scan domain.VulnerabilityScan) (domain.ScannerEvidence, bool, error) {
	var evidence domain.ScannerEvidence
	store, ok := s.store.(spi.ScannerEvidenceStore)
	if s.sidecar == nil || !ok {
		return evidence, false, domain.InvalidState("sidecar scanner is not configured")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	profile := wire.InputProfile(p.AssetPath)
	status, err := s.sidecar.Status(ctx)
	if err != nil {
		return evidence, false, err
	}
	if status.DBReady && status.SyftVersion != "" && status.GrypeVersion != "" && status.DBVersion != "" {
		evidence, err = store.GetScannerEvidence(ctx, p.SHA256, profile, status.EngineVersion(), status.DBVersion, false)
		if err == nil {
			return evidence, true, nil
		}
		if !domain.IsCode(err, domain.ErrCodeNotFound) {
			return evidence, false, err
		}
	}
	repo, err := s.source.GetRepository(ctx, p.RepoID)
	if err != nil {
		return evidence, false, err
	}
	blob, err := s.resolve(ctx, repo.PoolID)
	if err != nil {
		return evidence, false, err
	}
	stream, err := blob.Open(ctx, p.SHA256)
	if err != nil {
		return evidence, false, domain.StorageError("open artifact for sidecar scan", err)
	}
	defer stream.Close()
	result, err := s.sidecar.Scan(ctx, p.AssetPath, p.SHA256, stream)
	if err != nil {
		return evidence, false, err
	}
	if result.SHA256 != scan.SHA256 || result.Profile != profile || !result.DBReady ||
		result.SyftVersion == "" || result.GrypeVersion == "" || result.DBVersion == "" ||
		result.DBBuiltAt.IsZero() || result.Findings == nil {
		return evidence, false, errors.New("sidecar result metadata does not match the scan")
	}
	if _, _, err = ValidateAndParseSBOM("cyclonedx", result.CycloneDX); err != nil {
		return evidence, false, err
	}
	if _, _, err = ValidateAndParseSBOM("spdx", result.SPDX); err != nil {
		return evidence, false, err
	}
	findings := scannerFindings(result.Findings)
	for _, finding := range findings {
		if finding.ID == "" {
			return evidence, false, errors.New("sidecar result is missing a vulnerability identifier")
		}
	}
	return domain.ScannerEvidence{
		SHA256: result.SHA256, InputProfile: profile, Engine: wire.Engine, EngineVersion: result.EngineVersion(),
		DBVersion: result.DBVersion, DBBuiltAt: result.DBBuiltAt, Findings: findings, CycloneDX: result.CycloneDX, SPDX: result.SPDX,
	}, false, nil
}
