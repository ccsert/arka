package security

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

func (s *Service) AllowPresignedDownload(ctx context.Context, repo domain.Repository) (bool, error) {
	policy, err := s.Policy(ctx, repo.ID)
	return !policy.QuarantineEnabled, err
}

func (s *Service) AllowUnbufferedDownload(ctx context.Context, repo domain.Repository) (bool, error) {
	policy, err := s.Policy(ctx, repo.ID)
	return !policy.QuarantineEnabled && !policy.BlockUnscanned && !policy.RequireSignature, err
}

func (s *Service) CheckDownload(ctx context.Context, repo domain.Repository, asset domain.Asset) error {
	err := s.evaluateDownloadPolicy(ctx, repo, asset)
	if problem, ok := domain.AsError(err); ok && problem.Code == domain.ErrCodeQuarantined {
		s.auditBlockedDownload(ctx, asset, problem.Message)
	}
	return err
}

func (s *Service) AssetSummary(ctx context.Context, repo domain.Repository, asset domain.Asset) (domain.AssetSecuritySummary, error) {
	summary, err := s.store.ReadAssetSecuritySummary(ctx, asset)
	if err != nil {
		return summary, err
	}
	err = s.evaluateDownloadPolicy(ctx, repo, asset)
	if problem, ok := domain.AsError(err); ok && problem.Code == domain.ErrCodeQuarantined {
		summary.Quarantined = true
		summary.QuarantineReason = problem.Message
		return summary, nil
	}
	return summary, err
}

func (s *Service) evaluateDownloadPolicy(ctx context.Context, repo domain.Repository, asset domain.Asset) error {
	policy, err := s.Policy(ctx, repo.ID)
	if err != nil || !policy.QuarantineEnabled {
		return err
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
		ok, err := s.store.HasVerifiedSignature(ctx, repo.ID, asset.Path, asset.SHA256)
		if err != nil {
			return err
		}
		if !ok {
			return domain.Quarantined("download blocked: verified signature required by repository security policy")
		}
	}
	scan, err := s.store.GetLatestCompletedScan(ctx, repo.ID, asset.Path, asset.SHA256, acceptedScanners(policy.ScannerDriver))
	if domain.IsCode(err, domain.ErrCodeNotFound) {
		if policy.BlockUnscanned {
			return domain.Quarantined("download blocked: asset has not passed vulnerability scanning yet")
		}
		return nil
	}
	if err != nil {
		return err
	}
	threshold := policy.BlockSeverity.Rank()
	if threshold == 0 {
		return domain.Internal("invalid repository block severity", nil)
	}
	var count int
	for _, finding := range scan.Findings {
		if finding.Severity.Rank() < threshold {
			continue
		}
		exempt := false
		for _, rule := range active {
			if strings.EqualFold(rule.CVEID, finding.ID) {
				exempt = true
				break
			}
		}
		if !exempt {
			count++
		}
	}
	if count > 0 {
		return domain.Quarantined(fmt.Sprintf("download blocked: %d vulnerabilities meet the %s threshold", count, policy.BlockSeverity))
	}
	return nil
}

func acceptedScanners(driver string) []string {
	switch driver {
	case "trivy", "grype":
		return []string{driver, "external"}
	default:
		return []string{"builtin", "trivy", "grype", "external"}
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

func (s *Service) auditBlockedDownload(ctx context.Context, asset domain.Asset, reason string) {
	s.emit(ctx, "asset.download.quarantined", "asset", asset.ID.String(), "rejected", struct {
		RepoID domain.RepoID `json:"repoId"`
		Path   string        `json:"path"`
		SHA256 string        `json:"sha256"`
		Reason string        `json:"reason"`
	}{asset.RepoID, asset.Path, asset.SHA256, reason})
}
