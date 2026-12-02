package security

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/scanner/wire"
	"github.com/ccsert/arka/internal/spi"
)

func (s *Service) AllowUnbufferedDownload(ctx context.Context, repo domain.Repository) (bool, error) {
	policy, err := s.Policy(ctx, repo.ID)
	mode := policy.LicensePolicy.Mode
	return !policy.QuarantineEnabled && !policy.BlockUnscanned && !policy.RequireSignature && (mode == "" || mode == domain.LicenseOff), err
}

func (s *Service) CheckDownload(ctx context.Context, repo domain.Repository, asset domain.Asset) error {
	_, err := s.CheckDownloadDelivery(ctx, repo, asset)
	return err
}

// CheckPromotionDownload evaluates the same evidence without download-side auditing or metrics.
func (s *Service) CheckPromotionDownload(ctx context.Context, repo domain.Repository, asset domain.Asset) error {
	return s.withDownloadSnapshot(ctx, func(ctx context.Context) error {
		var result licenseDownloadResult
		err := s.evaluatePolicyAtSnapshot(ctx, repo, asset, &result)
		if result.err != nil && result.assessment.Mode == domain.LicenseAudit {
			return result.quarantineErr
		}
		return err
	})
}

func (s *Service) CheckDownloadDelivery(ctx context.Context, repo domain.Repository, asset domain.Asset) (spi.DownloadDelivery, error) {
	var result licenseDownloadResult
	err := s.withDownloadSnapshot(ctx, func(ctx context.Context) error {
		return s.evaluatePolicyAtSnapshot(ctx, repo, asset, &result)
	})
	if result.err != nil && result.assessment.Mode == domain.LicenseAudit {
		// A failed query can abort the read transaction. The vulnerability
		// gate already completed under the same policy snapshot.
		err = result.quarantineErr
	}
	s.recordLicenseDownload(ctx, result, repo, asset)
	if problem, ok := domain.AsError(err); ok && problem.Code == domain.ErrCodeQuarantined {
		s.auditBlockedDownload(ctx, repo, asset, problem.Message)
	}
	return result.delivery, err
}

func (s *Service) AssetSummary(ctx context.Context, repo domain.Repository, asset domain.Asset) (domain.AssetSecuritySummary, error) {
	var summary domain.AssetSecuritySummary
	_, hasEvidenceStore := s.store.(spi.LicenseEvidenceStore)
	result := licenseDownloadResult{includeOff: hasEvidenceStore}
	err := s.withDownloadSnapshot(ctx, func(ctx context.Context) error {
		var err error
		summary, err = s.store.ReadAssetSecuritySummary(ctx, asset)
		if err != nil {
			return err
		}
		return s.evaluatePolicyAtSnapshot(ctx, repo, asset, &result)
	})
	if result.err != nil {
		return summary, result.err
	}
	if result.assessment.Mode != "" {
		summary.License = &result.assessment
	}
	if problem, ok := domain.AsError(err); ok && problem.Code == domain.ErrCodeQuarantined {
		summary.Quarantined = true
		summary.QuarantineReason = problem.Message
		return summary, nil
	}
	return summary, err
}

func (s *Service) withDownloadSnapshot(ctx context.Context, read func(context.Context) error) error {
	if evidence, ok := s.store.(interface{ HasMetadataDownloadSnapshot(context.Context) bool }); ok && evidence.HasMetadataDownloadSnapshot(ctx) {
		return read(ctx)
	}
	if snapshots, ok := s.store.(interface {
		WithReadSnapshot(context.Context, func(context.Context) error) error
	}); ok {
		return snapshots.WithReadSnapshot(ctx, read)
	}
	return read(ctx)
}

func (s *Service) evaluatePolicyAtSnapshot(ctx context.Context, repo domain.Repository, asset domain.Asset, result *licenseDownloadResult) error {
	policy, err := s.Policy(ctx, repo.ID)
	if err != nil {
		return err
	}
	mode := policy.LicensePolicy.Mode
	result.delivery = spi.DownloadDelivery{AllowPresign: !policy.QuarantineEnabled, NoStore: mode == domain.LicenseEnforce}
	result.quarantineErr = s.evaluateQuarantine(ctx, policy, repo, asset)
	if result.quarantineErr != nil && !domain.IsCode(result.quarantineErr, domain.ErrCodeQuarantined) {
		return result.quarantineErr
	}
	if (mode != "" && mode != domain.LicenseOff) || result.includeOff {
		result.repoID, result.revision = repo.ID, policy.PolicyRevision
		result.assessment, result.err = s.checkLicense(ctx, policy, repo, asset)
		if result.err != nil {
			result.assessment.Mode = mode
			return result.err
		}
		if result.assessment.Outcome == domain.LicenseBlocked {
			return domain.LicenseDownloadBlocked(result.assessment, repo.ID)
		}
		if mode == domain.LicenseEnforce && result.assessment.Outcome == domain.LicenseExempted {
			// A presigned URL cannot be re-evaluated when the exemption expires.
			result.delivery.AllowPresign = false
		}
	}
	return result.quarantineErr
}

func (s *Service) evaluateQuarantine(ctx context.Context, policy domain.SecurityPolicy, repo domain.Repository, asset domain.Asset) error {
	if !policy.QuarantineEnabled {
		return nil
	}
	rules, err := s.store.ListQuarantineAllowlists(ctx, repo.ID)
	if err != nil {
		return err
	}
	now := time.Now()
	active := make([]domain.QuarantineAllowlist, 0, len(rules))
	for _, rule := range rules {
		if rule.ExpiresAt != nil && !rule.ExpiresAt.After(now) {
			continue
		}
		if !matchesAsset(rule, asset) {
			continue
		}
		if rule.CVEID == "" && (rule.AssetPath != "" || rule.SHA256 != "") {
			return nil
		}
		active = append(active, rule)
	}
	if policy.RequireSignature {
		signatureRepo := repo.ID
		if repo.Type == domain.RepoTypeGroup {
			signatureRepo = asset.RepoID
		}
		ok, err := s.store.HasVerifiedSignature(ctx, signatureRepo, asset.Path, asset.SHA256)
		if err != nil {
			return err
		}
		if !ok {
			return domain.Quarantined("download blocked: verified signature required by repository security policy")
		}
	}
	findings, found, err := s.policyFindings(ctx, policy, repo, asset)
	if err != nil {
		return err
	}
	if !found && policy.BlockUnscanned {
		return domain.Quarantined("download blocked: asset has not passed vulnerability scanning yet")
	}
	if !found {
		return nil
	}
	threshold := policy.BlockSeverity.Rank()
	if threshold == 0 {
		return domain.Internal("invalid repository block severity", nil)
	}
	ignored := make(map[string]struct{}, len(policy.IgnoredVulnerabilityIDs)+len(active))
	for _, id := range policy.IgnoredVulnerabilityIDs {
		ignored[strings.ToUpper(id)] = struct{}{}
	}
	for _, rule := range active {
		ignored[strings.ToUpper(rule.CVEID)] = struct{}{}
	}
	blocked := make(map[domain.VulnerabilityFinding]struct{})
	for _, finding := range findings {
		if finding.Severity.Rank() < threshold {
			continue
		}
		if _, exempt := ignored[strings.ToUpper(finding.ID)]; !exempt {
			blocked[finding] = struct{}{}
		}
	}
	if len(blocked) > 0 {
		return domain.Quarantined(fmt.Sprintf("download blocked: %d vulnerabilities meet the %s threshold", len(blocked), policy.BlockSeverity))
	}
	return nil
}

// Reuse only raw, digest-bound sidecar findings. Every group and source
// repository evaluates them independently using its own policy and exceptions.
func (s *Service) policyFindings(ctx context.Context, policy domain.SecurityPolicy, repo domain.Repository, asset domain.Asset) ([]domain.VulnerabilityFinding, bool, error) {
	accepted := acceptedScanners(policy.ScannerDriver)
	scanRepo := repo.ID
	if repo.Type == domain.RepoTypeGroup {
		scanRepo = asset.RepoID
	}
	scan, err := s.store.GetLatestCompletedScan(ctx, scanRepo, asset.Path, asset.SHA256, accepted)
	found := err == nil
	if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
		return nil, false, err
	}
	if !slices.Contains(accepted, wire.SidecarDriver) {
		return scan.Findings, found, nil
	}
	reuse := repo.Type == domain.RepoTypeGroup && policy.GroupScanReuse
	for _, group := range repo.GroupAncestors {
		if reuse {
			break
		}
		ancestor, err := s.Policy(ctx, group.ID)
		if err != nil {
			return nil, false, err
		}
		reuse = ancestor.GroupScanReuse
	}
	store, ok := s.store.(spi.ScannerEvidenceStore)
	if !reuse || !ok {
		return scan.Findings, found, nil
	}
	shared, err := store.GetScannerFindings(ctx, asset.SHA256, wire.InputProfile(asset.Path))
	if domain.IsCode(err, domain.ErrCodeNotFound) {
		return scan.Findings, found, nil
	}
	if err != nil {
		return nil, false, err
	}
	return append(scan.Findings, shared...), true, nil
}

func acceptedScanners(driver string) []string {
	switch driver {
	case wire.SidecarDriver:
		return []string{wire.SidecarDriver}
	case "trivy", "grype":
		return []string{driver, "external"}
	default:
		return []string{"builtin", "trivy", "grype", "external", wire.SidecarDriver}
	}
}

func matchesAsset(rule domain.QuarantineAllowlist, asset domain.Asset) bool {
	if rule.SHA256 != "" && !strings.EqualFold(rule.SHA256, asset.SHA256) {
		return false
	}
	if rule.AssetPath == "" {
		return true
	}
	if strings.HasSuffix(rule.AssetPath, "/") {
		return strings.HasPrefix(asset.Path, rule.AssetPath)
	}
	return asset.Path == rule.AssetPath
}

func (s *Service) auditBlockedDownload(ctx context.Context, repo domain.Repository, asset domain.Asset, reason string) {
	s.emit(ctx, repo, "asset.download.quarantined", "asset", asset.ID.String(), "rejected", struct {
		RepoID domain.RepoID `json:"repoId"`
		Path   string        `json:"path"`
		SHA256 string        `json:"sha256"`
		Reason string        `json:"reason"`
	}{asset.RepoID, asset.Path, asset.SHA256, reason})
}
