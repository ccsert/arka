package security

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/scanner/wire"
	"github.com/ccsert/arka/internal/spi"
)

func (s *Service) ReadGeneratedSBOM(ctx context.Context, asset domain.Asset, groupReuse bool) (domain.ScannerEvidence, error) {
	var evidence domain.ScannerEvidence
	store, ok := s.store.(spi.ScannerEvidenceStore)
	if !ok {
		return evidence, domain.NotFound("generated SBOM not found")
	}
	profile := wire.InputProfile(asset.Path)
	if groupReuse {
		return store.GetLatestScannerEvidence(ctx, asset.SHA256, profile)
	}
	scan, err := s.store.GetLatestCompletedScan(ctx, asset.RepoID, asset.Path, asset.SHA256, []string{wire.SidecarDriver})
	if err != nil {
		return evidence, err
	}
	return store.GetScannerEvidence(ctx, asset.SHA256, scan.ScannerInputProfile, scan.ScannerEngineVersion, scan.ScannerDBVersion, true)
}
