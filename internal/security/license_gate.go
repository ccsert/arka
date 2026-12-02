package security

import (
	"context"
	"log/slog"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/security/license"
	"github.com/ccsert/arka/internal/spi"
)

type licenseDownloadResult struct {
	assessment    domain.LicenseAssessment
	delivery      spi.DownloadDelivery
	repoID        domain.RepoID
	revision      int64
	err           error
	quarantineErr error
	includeOff    bool
}

func (s *Service) checkLicense(ctx context.Context, policy domain.SecurityPolicy, repo domain.Repository, asset domain.Asset) (domain.LicenseAssessment, error) {
	shared, err := s.groupLicenseReuse(ctx, policy, repo)
	if err != nil {
		return domain.LicenseAssessment{}, err
	}
	evidence, err := s.readLicenseEvidence(ctx, []domain.Asset{asset}, shared)
	if err != nil {
		return domain.LicenseAssessment{}, err
	}
	return license.Compile(policy.LicensePolicy).Evaluate(evidence[0], asset.Path, time.Now()), nil
}

func (s *Service) groupLicenseReuse(ctx context.Context, policy domain.SecurityPolicy, repo domain.Repository) (bool, error) {
	if repo.Type != domain.RepoTypeGroup {
		return false, nil
	}
	if policy.GroupScanReuse {
		return true, nil
	}
	for _, parent := range repo.GroupAncestors {
		ancestor, err := s.Policy(ctx, parent.ID)
		if err != nil {
			return false, err
		}
		if ancestor.GroupScanReuse {
			return true, nil
		}
	}
	return false, nil
}

func (s *Service) readLicenseEvidence(ctx context.Context, assets []domain.Asset, shared bool) ([]*domain.LicenseEvidence, error) {
	if store, ok := s.store.(spi.LicenseEvidenceStore); ok {
		return store.ReadLicenseEvidence(ctx, assets, shared)
	}
	return nil, domain.StorageError("scanner license evidence storage unavailable", nil)
}

func (s *Service) AssetLicense(ctx context.Context, repo domain.Repository, asset domain.Asset) (assessment domain.LicenseAssessment, err error) {
	err = s.withDownloadSnapshot(ctx, func(ctx context.Context) error {
		policy, err := s.Policy(ctx, repo.ID)
		if err != nil {
			return err
		}
		assessment, err = s.checkLicense(ctx, policy, repo, asset)
		return err
	})
	return assessment, err
}

func (s *Service) recordLicenseDownload(ctx context.Context, result licenseDownloadResult, repo domain.Repository, asset domain.Asset) {
	v := result.assessment
	if v.Mode == "" || v.Mode == domain.LicenseOff {
		return
	}
	outcome := string(v.Outcome)
	if result.err != nil {
		outcome = "error"
		slog.ErrorContext(ctx, "evaluate download license policy", "repository", result.repoID, "asset", asset.ID, "error", result.err)
	}
	if s.observeLicense != nil {
		s.observeLicense(string(v.Mode), outcome)
	}
	type auditViolation struct {
		ComponentName     string `json:"componentName"`
		ComponentVersion  string `json:"componentVersion"`
		PURL              string `json:"purl"`
		LicenseExpression string `json:"licenseExpression"`
		Reason            string `json:"reason"`
		Exempted          bool   `json:"exempted"`
	}
	violations := make([]auditViolation, 0, len(v.Violations))
	for _, item := range v.Violations {
		violations = append(violations, auditViolation(item))
	}
	s.emit(ctx, repo, "asset.download.license_evaluated", "asset", asset.ID.String(), outcome, struct {
		RepoID                domain.RepoID            `json:"repoId"`
		SourceRepoID          domain.RepoID            `json:"sourceRepoId"`
		Path                  string                   `json:"path"`
		SHA256                string                   `json:"sha256"`
		PolicyRevision        int64                    `json:"policyRevision"`
		Mode                  domain.LicensePolicyMode `json:"mode"`
		Outcome               string                   `json:"outcome"`
		UnknownComponentCount int                      `json:"unknownComponentCount"`
		Violations            []auditViolation         `json:"violations"`
	}{result.repoID, asset.RepoID, asset.Path, asset.SHA256, result.revision, v.Mode, outcome, v.Evidence.UnknownComponentCount, violations})
}
