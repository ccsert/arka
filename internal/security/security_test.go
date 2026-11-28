package security

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/events"
	"github.com/ccsert/arka/internal/spi"
)

func TestScannerReports(t *testing.T) {
	trivy := []byte(`{"SchemaVersion":2,"ArtifactName":"package-lock.json","Results":[{"Target":"package-lock.json","Class":"lang-pkgs","Type":"npm","Vulnerabilities":[{"VulnerabilityID":"CVE-2021-23337","PkgName":"lodash","InstalledVersion":"4.17.20","FixedVersion":"4.17.21","PrimaryURL":"https://avd.aquasec.com/nvd/cve-2021-23337","Severity":"HIGH"}]}]}`)
	grype := []byte(`{"matches":[{"vulnerability":{"id":"CVE-2021-23337","dataSource":"https://nvd.nist.gov/vuln/detail/CVE-2021-23337","severity":"High","fix":{"versions":["4.17.21"],"state":"fixed"}},"artifact":{"name":"lodash","version":"4.17.20","type":"npm"}}],"descriptor":{"name":"grype"}}`)
	for _, tc := range []struct {
		name  string
		raw   []byte
		parse func([]byte) ([]domain.VulnerabilityFinding, error)
	}{{"trivy", trivy, parseTrivy}, {"grype", grype, parseGrype}} {
		t.Run(tc.name, func(t *testing.T) {
			found, err := tc.parse(tc.raw)
			if err != nil || len(found) != 1 || found[0].ID != "CVE-2021-23337" || found[0].Severity != domain.SeverityHigh || found[0].FixedVersion != "4.17.21" {
				t.Fatalf("findings: %+v, %v", found, err)
			}
			if _, err := tc.parse([]byte(`{}`)); err == nil {
				t.Fatal("accepted incomplete report")
			}
		})
	}
}

func TestBuiltinAndSBOM(t *testing.T) {
	spdx := `{"spdxVersion":"SPDX-2.3","SPDXID":"SPDXRef-DOCUMENT","name":"demo","packages":[{"name":"ARKA-TEST-CVE-HIGH-2026-0002","versionInfo":"1.0.0"}]}`
	cyclone := `{"bomFormat":"CycloneDX","specVersion":"1.6","components":[{"name":"arka-demo-vulnerable","version":"1.0.0"},{"name":"other"}]}`
	for _, tc := range []struct {
		format, raw, version string
		count                int
	}{{"spdx", spdx, "SPDX-2.3", 1}, {"cyclonedx", cyclone, "1.6", 2}} {
		ver, count, err := ValidateAndParseSBOM(tc.format, []byte(tc.raw))
		if err != nil || ver != tc.version || count != tc.count {
			t.Fatalf("parsed SBOM: %q, %d, %v", ver, count, err)
		}
	}
	for _, raw := range []string{`{"spdxVersion":"SPDX-2.3","packages":[]}`, `{"spdxVersion":"SPDX-2.3","SPDXID":"SPDXRef-DOCUMENT","packages":[]}`} {
		if _, _, err := ValidateAndParseSBOM("spdx", []byte(raw)); !domain.IsCode(err, domain.ErrCodeInvalidInput) {
			t.Fatalf("accepted incomplete SPDX SBOM: %q", raw)
		}
	}
	for _, raw := range []string{`{`, `null`, `{"bomFormat":"SPDX","specVersion":"1.6"}`, `{"bomFormat":"CycloneDX","specVersion":"1.6","components":[null]}`} {
		if _, _, err := ValidateAndParseSBOM("cyclonedx", []byte(raw)); !domain.IsCode(err, domain.ErrCodeInvalidInput) {
			t.Fatalf("accepted bad SBOM: %q", raw)
		}
	}
	path := filepath.Join(t.TempDir(), "artifact.json")
	// Force the marker across the scanner read boundary.
	raw := strings.Repeat(" ", (64<<10)-12) + "ARKA-TEST-CVE-CRITICAL-2026-0001"
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	items, err := scanBuiltin(context.Background(), path, "artifact.json", "digest", []domain.AssetSBOM{{SHA256: "digest", Document: []byte(spdx)}, {SHA256: "digest", Document: []byte(cyclone)}, {SHA256: "old", Document: []byte("ARKA-TEST-CVE-LOW-2026-0003")}})
	if err != nil || len(items) != 3 || items[0].ID != "CVE-2026-0002" || items[1].ID != "CVE-2026-0003" || items[2].ID != "CVE-2026-0001" {
		t.Fatalf("builtin result %+v, %v", items, err)
	}
}

type guardStore struct {
	spi.SecurityStore
	policy    domain.SecurityPolicy
	rules     []domain.QuarantineAllowlist
	scan      domain.VulnerabilityScan
	verified  bool
	scanError error
}

func (s guardStore) GetSecurityPolicyByRepo(context.Context, domain.RepoID) (domain.SecurityPolicy, error) {
	return s.policy, nil
}
func (s guardStore) ListQuarantineAllowlists(context.Context, domain.RepoID) ([]domain.QuarantineAllowlist, error) {
	return s.rules, nil
}
func (s guardStore) HasVerifiedSignature(context.Context, domain.RepoID, string, string) (bool, error) {
	return s.verified, nil
}
func (s guardStore) GetLatestCompletedScan(_ context.Context, _ domain.RepoID, _, _ string, scanners []string) (domain.VulnerabilityScan, error) {
	if s.scanError != nil {
		return s.scan, s.scanError
	}
	if len(scanners) > 0 && s.scan.Scanner != "" {
		allowed := false
		for _, sc := range scanners {
			if sc == s.scan.Scanner {
				allowed = true
				break
			}
		}
		if !allowed {
			return domain.VulnerabilityScan{}, domain.NotFound("scan from accepted scanner missing")
		}
	}
	return s.scan, nil
}

func TestQuarantineMatrix(t *testing.T) {
	repo := domain.Repository{ID: domain.NewRepoID()}
	asset := domain.Asset{ID: domain.NewAssetID(), RepoID: repo.ID, Path: "dir/file", SHA256: "digest"}
	policy := DefaultPolicy(repo.ID)
	policy.QuarantineEnabled = true
	notFound := domain.NotFound("scan missing")
	expired := time.Now().Add(-time.Minute)
	scan := domain.VulnerabilityScan{Scanner: "builtin", Findings: []domain.VulnerabilityFinding{{ID: "CVE-1", Severity: domain.SeverityCritical}, {ID: "CVE-2", Severity: domain.SeverityHigh}}}
	for _, tc := range []struct {
		name    string
		mutate  func(*guardStore)
		blocked bool
	}{
		{"default blocks critical", func(*guardStore) {}, true},
		{"disabled", func(s *guardStore) { s.policy.QuarantineEnabled = false }, false},
		{"CVE exception and higher threshold", func(s *guardStore) { s.rules = []domain.QuarantineAllowlist{{CVEID: "cve-1", AssetPath: "dir/"}} }, false},
		{"trailing slash excludes file named dir", func(s *guardStore) {
			s.rules = []domain.QuarantineAllowlist{{AssetPath: "dir/file/"}}
		}, true},
		{"trivy policy ignores builtin clean scan when blockUnscanned enabled", func(s *guardStore) {
			s.policy.ScannerDriver = "trivy"
			s.policy.BlockUnscanned = true
			s.scan = domain.VulnerabilityScan{Scanner: "builtin", Findings: nil}
		}, true},
		{"trivy policy accepts trivy clean scan", func(s *guardStore) {
			s.policy.ScannerDriver = "trivy"
			s.policy.BlockUnscanned = true
			s.scan = domain.VulnerabilityScan{Scanner: "trivy", Findings: nil}
		}, false},
		{"CVE exception does not bypass other findings", func(s *guardStore) {
			s.policy.BlockSeverity = domain.SeverityHigh
			s.rules = []domain.QuarantineAllowlist{{CVEID: "CVE-1"}}
		}, true},
		{"exception must match all asset selectors", func(s *guardStore) {
			s.rules = []domain.QuarantineAllowlist{{CVEID: "CVE-1", AssetPath: "dir/", SHA256: "wrong"}}
		}, true},
		{"segment prefix excludes neighbors", func(s *guardStore) { s.rules = []domain.QuarantineAllowlist{{AssetPath: "di"}} }, true},
		{"expired exception", func(s *guardStore) { s.rules = []domain.QuarantineAllowlist{{CVEID: "CVE-1", ExpiresAt: &expired}} }, true},
		{"asset break glass precedes missing signature", func(s *guardStore) {
			s.policy.RequireSignature = true
			s.rules = []domain.QuarantineAllowlist{{SHA256: "digest"}}
		}, false},
		{"missing scan allowed", func(s *guardStore) { s.scanError = notFound }, false},
		{"missing scan blocked", func(s *guardStore) { s.scanError = notFound; s.policy.BlockUnscanned = true }, true},
		{"missing signature blocked", func(s *guardStore) { s.scanError = notFound; s.policy.RequireSignature = true }, true},
		{"verified signature allowed", func(s *guardStore) { s.scanError = notFound; s.policy.RequireSignature = true; s.verified = true }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &guardStore{policy: policy, scan: scan}
			tc.mutate(store)
			bus := events.NewBus()
			var audited bool
			bus.Subscribe(func(_ context.Context, ev spi.Event) {
				audited = ev.Action == "asset.download.quarantined" && ev.ResourceID == asset.ID.String()
			})
			svc := NewService(store, nil, nil, bus)
			err := svc.CheckDownload(context.Background(), repo, asset)
			if tc.blocked {
				if !domain.IsCode(err, domain.ErrCodeQuarantined) || !audited {
					t.Fatalf("expected audited quarantine, got %v, audited %t", err, audited)
				}
			} else if err != nil || audited {
				t.Fatalf("expected download, got %v", err)
			}
		})
	}
	upstream := errors.New("unavailable")
	svc := NewService(guardStore{policy: policy, scanError: upstream}, nil, nil, nil)
	if err := svc.CheckDownload(context.Background(), repo, asset); !errors.Is(err, upstream) {
		t.Fatalf("scan storage failure was swallowed: %v", err)
	}
}

type unavailableLicenseStore struct {
	guardStore
}

func (unavailableLicenseStore) ReadLicenseEvidence(context.Context, []domain.Asset, bool) ([]*domain.LicenseEvidence, error) {
	return nil, domain.StorageError("scanner license evidence unavailable", nil)
}

func TestLicenseEvidenceFailurePreservesOtherDownloadGates(t *testing.T) {
	repo := domain.Repository{ID: domain.NewRepoID()}
	asset := domain.Asset{ID: domain.NewAssetID(), RepoID: repo.ID, Path: "file.tgz"}
	store := &unavailableLicenseStore{guardStore{policy: DefaultPolicy(repo.ID)}}
	svc := NewService(store, nil, nil, nil)
	var mode, outcome string
	svc.SetLicenseObserver(func(m, o string) { mode, outcome = m, o })
	store.policy.LicensePolicy.Mode = domain.LicenseAudit
	if err := svc.CheckDownload(t.Context(), repo, asset); err != nil || mode != "audit" || outcome != "error" {
		t.Fatalf("audit license evidence failure = %v, %s/%s", err, mode, outcome)
	}
	store.policy.QuarantineEnabled, store.policy.BlockUnscanned = true, true
	store.scanError = domain.NotFound("scan missing")
	if err := svc.CheckDownload(t.Context(), repo, asset); !domain.IsCode(err, domain.ErrCodeQuarantined) {
		t.Fatalf("audit failure bypassed vulnerability quarantine: %v", err)
	}
	store.policy.QuarantineEnabled = false
	store.policy.LicensePolicy.Mode = domain.LicenseEnforce
	if err := svc.CheckDownload(t.Context(), repo, asset); !domain.IsCode(err, domain.ErrCodeStorageError) || mode != "enforce" || outcome != "error" {
		t.Fatalf("enforce license evidence failure = %v, %s/%s", err, mode, outcome)
	}
}
