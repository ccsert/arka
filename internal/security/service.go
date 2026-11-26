package security

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type Source interface {
	GetRepository(context.Context, domain.RepoID) (domain.Repository, error)
}

type Service struct {
	store   spi.SecurityStore
	source  Source
	resolve func(context.Context, domain.PoolID) (spi.BlobStore, error)
	events  spi.EventBus
}

var _ spi.DownloadGuard = (*Service)(nil)

func NewService(store spi.SecurityStore, source Source, resolve func(context.Context, domain.PoolID) (spi.BlobStore, error), events spi.EventBus) *Service {
	return &Service{store: store, source: source, resolve: resolve, events: events}
}

func DefaultPolicy(repo domain.RepoID) domain.SecurityPolicy {
	return domain.SecurityPolicy{RepoID: repo, BlockSeverity: domain.SeverityCritical, ScannerDriver: "builtin"}
}

func (s *Service) Policy(ctx context.Context, repo domain.RepoID) (domain.SecurityPolicy, error) {
	policy, err := s.store.GetSecurityPolicyByRepo(ctx, repo)
	if domain.IsCode(err, domain.ErrCodeNotFound) {
		return DefaultPolicy(repo), nil
	}
	return policy, err
}

func (s *Service) Attach(bus spi.EventBus) {
	bus.Subscribe(func(ctx context.Context, ev spi.Event) {
		if ev.Action != "asset.published" {
			return
		}
		var detail spi.AssetPublishedDetail
		if err := json.Unmarshal(ev.Detail, &detail); err != nil {
			slog.Error("decode published asset event", "error", err)
			return
		}
		// A client disconnect after committing an asset must not cancel its enqueue.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		policy, err := s.Policy(ctx, detail.RepoID)
		if err == nil && policy.ScanOnPublish {
			_, err = s.SubmitScan(ctx, domain.Asset{ID: detail.AssetID, RepoID: detail.RepoID, Path: detail.Path, SHA256: detail.SHA256}, policy.ScannerDriver, nil)
		}
		if err != nil {
			slog.Error("enqueue vulnerability scan", "asset", detail.AssetID, "error", err)
		}
	})
}

func ValidScanner(scanner string) bool {
	return scanner == "builtin" || scanner == "trivy" || scanner == "grype"
}

func (s *Service) SubmitScan(ctx context.Context, asset domain.Asset, scanner string, findings []domain.VulnerabilityFinding) (domain.VulnerabilityScan, error) {
	scan := domain.VulnerabilityScan{ID: domain.NewVulnerabilityScanID(), RepoID: asset.RepoID, AssetID: &asset.ID, AssetPath: asset.Path, SHA256: asset.SHA256, Scanner: scanner, Status: "pending"}
	if findings != nil {
		if scanner == "" {
			scan.Scanner = "external"
		}
		for _, finding := range findings {
			if finding.ID == "" || (finding.Severity.Rank() == 0 && finding.Severity != domain.SeverityUnknown) {
				return scan, domain.InvalidInput("invalid vulnerability finding")
			}
		}
		return s.complete(ctx, scan, findings)
	}
	if !ValidScanner(scanner) {
		return scan, domain.InvalidInput("unsupported scanner driver")
	}
	payload, err := json.Marshal(spi.ScanJobPayload{ScanID: scan.ID, RepoID: scan.RepoID, AssetID: asset.ID, AssetPath: scan.AssetPath, SHA256: scan.SHA256, Scanner: scan.Scanner})
	if err != nil {
		return scan, domain.Internal("encode scan job", err)
	}
	jobID := domain.AsyncJobID{UUID: scan.ID.UUID}
	return s.store.QueueVulnerabilityScan(ctx, scan, domain.AsyncJob{ID: jobID, Kind: domain.JobKindVulnerabilityScan, RepoID: &scan.RepoID, Payload: payload, CreatedBy: auth.PrincipalFrom(ctx).Username})
}

func (s *Service) ExecuteScanJob(ctx context.Context, p spi.ScanJobPayload) (domain.VulnerabilityScan, error) {
	scan, err := s.store.GetVulnerabilityScan(ctx, p.ScanID)
	if err != nil {
		return scan, err
	}
	if scan.AssetID == nil || *scan.AssetID != p.AssetID || scan.RepoID != p.RepoID || scan.SHA256 != p.SHA256 || scan.AssetPath != p.AssetPath || scan.Scanner != p.Scanner {
		return scan, domain.InvalidInput("scan job payload does not match its record")
	}
	// The scan can be committed just before a worker loses its lease.
	if scan.Status == "completed" {
		return scan, nil
	}
	scan.Status, scan.ErrorMessage = "running", ""
	scan, err = s.store.SaveVulnerabilityScan(ctx, scan)
	if err != nil {
		return scan, err
	}
	findings, err := s.scan(ctx, p)
	if err != nil {
		scan.Status, scan.ErrorMessage = "failed", err.Error()
		saved, saveErr := s.store.SaveVulnerabilityScan(ctx, scan)
		return saved, errors.Join(err, saveErr)
	}
	return s.complete(ctx, scan, findings)
}

type contextReader struct {
	ctx context.Context
	io.Reader
}

func (r contextReader) Read(buf []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(buf)
}

func (s *Service) scan(ctx context.Context, p spi.ScanJobPayload) ([]domain.VulnerabilityFinding, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	repo, err := s.source.GetRepository(ctx, p.RepoID)
	if err != nil {
		return nil, err
	}
	blob, err := s.resolve(ctx, repo.PoolID)
	if err != nil {
		return nil, err
	}
	stream, err := blob.Open(ctx, p.SHA256)
	if err != nil {
		return nil, domain.StorageError("open artifact for scanning", err)
	}
	defer stream.Close()
	dir, err := os.MkdirTemp("", "arka-scan-*")
	if err != nil {
		return nil, domain.Internal("create scanner directory", err)
	}
	defer os.RemoveAll(dir)
	name := filepath.Base(p.AssetPath)
	if name == "." || name == ".." || name == string(filepath.Separator) {
		name = "artifact"
	}
	tmp, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, domain.Internal("create scanner input", err)
	}
	sum := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(tmp, sum), contextReader{ctx, stream})
	if err := errors.Join(copyErr, tmp.Close()); err != nil {
		return nil, domain.StorageError("stage scanner input", err)
	}
	if hex.EncodeToString(sum.Sum(nil)) != p.SHA256 {
		return nil, domain.ChecksumMismatch("scanner input digest does not match asset")
	}
	if p.Scanner == "builtin" {
		docs, err := s.store.ListAssetSBOMs(ctx, p.RepoID, p.AssetPath)
		if err != nil {
			return nil, err
		}
		return scanBuiltin(ctx, tmp.Name(), p.AssetPath, p.SHA256, docs)
	}
	return scanCLI(ctx, p.Scanner, tmp.Name())
}

func (s *Service) complete(ctx context.Context, scan domain.VulnerabilityScan, findings []domain.VulnerabilityFinding) (domain.VulnerabilityScan, error) {
	now := time.Now().UTC()
	scan.Status, scan.ScannedAt, scan.Findings = "completed", &now, findings
	for _, finding := range findings {
		switch finding.Severity {
		case domain.SeverityCritical:
			scan.CriticalCount++
		case domain.SeverityHigh:
			scan.HighCount++
		case domain.SeverityMedium:
			scan.MediumCount++
		case domain.SeverityLow:
			scan.LowCount++
		default:
			scan.UnknownCount++
		}
	}
	saved, err := s.store.SaveVulnerabilityScan(ctx, scan)
	if err == nil {
		s.emit(ctx, "security.scan.completed", "vulnerability_scan", saved.ID.String(), "success", struct {
			RepoID  domain.RepoID `json:"repoId"`
			Path    string        `json:"path"`
			SHA256  string        `json:"sha256"`
			Scanner string        `json:"scanner"`
		}{saved.RepoID, saved.AssetPath, saved.SHA256, saved.Scanner})
	}
	return saved, err
}

func (s *Service) emit(ctx context.Context, action, resource, id, outcome string, detail any) {
	if s.events == nil {
		return
	}
	raw, _ := json.Marshal(detail)
	s.events.Publish(ctx, spi.Event{Action: action, ResourceType: resource, ResourceID: id, Outcome: outcome, Actor: auth.PrincipalFrom(ctx).Username, RequestID: auth.RequestIDFrom(ctx), Detail: raw})
}
