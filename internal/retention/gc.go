package retention

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

// BlobStoreResolver resolves a storage pool ID to its physical BlobStore backend.
type BlobStoreResolver func(ctx context.Context, poolID domain.PoolID) (spi.BlobStore, error)

// Service executes repository retention policies and race-safe unreferenced blob garbage collection.
type retentionAssets interface {
	ListAssets(context.Context, domain.RepoID, string, int, int) ([]domain.Asset, int64, error)
	semanticSnapshotStore
	DeleteAssetsIfUnchanged(context.Context, domain.RepoID, []domain.Asset) ([]domain.AssetID, error)
}

type Service struct {
	repos     spi.RepositoryStore
	artifacts retentionAssets
	retention spi.RetentionStore
	resolveBS BlobStoreResolver
	events    spi.EventBus
	now       func() time.Time
	locker    spi.LeaseStore
	semantic  semanticRuntime
}

func NewService(
	repos spi.RepositoryStore,
	artifacts retentionAssets,
	retention spi.RetentionStore,
	resolveBS BlobStoreResolver,
	events spi.EventBus,
) *Service {
	return &Service{
		repos:     repos,
		artifacts: artifacts,
		retention: retention,
		resolveBS: resolveBS,
		events:    events,
		now:       func() time.Time { return time.Now().UTC() },
	}
}

// SetLocker configures cluster-wide exclusion before the service is started.
func (s *Service) SetLocker(locker spi.LeaseStore) { s.locker = locker }

type semanticRuntime interface {
	RecheckAdmin(context.Context, domain.Principal) error
	Formats() *spi.FormatRegistry
	WithPreparedPublication(context.Context, domain.RepoID, []spi.PutAssetRequest, func(context.Context) error, func(context.Context) error) error
}

func (s *Service) SetSemanticRuntime(rt semanticRuntime) { s.semantic = rt }

func withMaintenanceLock[T any](ctx context.Context, locker spi.LeaseStore, key string, run func(context.Context) (T, error)) (T, error) {
	if locker == nil {
		return run(ctx)
	}
	var result T
	ok, err := locker.TryWithAdvisoryLock(ctx, key, func(ctx context.Context) error {
		var runErr error
		result, runErr = run(ctx)
		return runErr
	})
	if !ok && err == nil {
		err = domain.Conflict("maintenance task already running on another replica")
	}
	return result, err
}

type retentionAuditDetail struct {
	Scheduled      bool     `json:"scheduled"`
	Versions       []string `json:"versions,omitempty"`
	PlanID         string   `json:"planId,omitempty"`
	RepoName       string   `json:"repoName"`
	DryRun         bool     `json:"dryRun"`
	EvaluatedCount int64    `json:"evaluatedCount"`
	DeletedAssets  int64    `json:"deletedAssets"`
	ReclaimedBytes int64    `json:"reclaimedBytes"`
}

type blobGCAuditDetail struct {
	DryRun         bool  `json:"dryRun"`
	OrphanedBlobs  int64 `json:"orphanedBlobs"`
	DeletedBlobs   int64 `json:"deletedBlobs"`
	ReclaimedBytes int64 `json:"reclaimedBytes"`
}

func selectAssetCandidates(assets []domain.Asset, match func(domain.Asset) bool, keep int) []domain.Asset {
	assets = slices.DeleteFunc(assets, func(a domain.Asset) bool { return !match(a) })

	// Order newest first by UpdatedAt DESC (tie-break CreatedAt DESC, Path ASC).
	sort.Slice(assets, func(i, j int) bool {
		ti, tj := assetTimestamp(assets[i]), assetTimestamp(assets[j])
		if !ti.Equal(tj) {
			return ti.After(tj)
		}
		if !assets[i].CreatedAt.Equal(assets[j].CreatedAt) {
			return assets[i].CreatedAt.After(assets[j].CreatedAt)
		}
		return assets[i].Path < assets[j].Path
	})

	return assets[min(keep, len(assets)):]
}

func (s *Service) auditRetention(ctx context.Context, actor domain.Principal, repo domain.Repository, res domain.RetentionRunResult) {
	var planID string
	if !res.PlanID.IsZero() {
		planID = res.PlanID.String()
	}
	if res.BlockedBy != "" {
		s.emit(ctx, actor, repo, "retention.blocked", "repository", repo.ID.String(), "denied", spi.RetentionBlockedEvent{
			PlanID: planID, RepoName: repo.Name, Reason: res.BlockedBy, Paused: res.Limit != nil && res.Limit.PauseOnBlock,
			CandidateFiles: res.DeletedAssets, CandidateBytes: res.ReclaimedBytes, RepositoryFiles: res.RepositoryFiles, Versions: res.Versions,
		})
		return
	}
	s.emit(ctx, actor, repo, "retention.run", "repository", repo.ID.String(), "success", retentionAuditDetail{
		PlanID: planID, Scheduled: res.Limit != nil, Versions: res.Versions,
		RepoName:       repo.Name,
		DryRun:         res.DryRun,
		EvaluatedCount: res.EvaluatedCount,
		DeletedAssets:  res.DeletedAssets,
		ReclaimedBytes: res.ReclaimedBytes,
	})
}

// RunBlobGC reclaims unreferenced blobs and resumes durable pending deletions.
func (s *Service) RunBlobGC(ctx context.Context, actor domain.Principal, dryRun bool, limit int) (domain.BlobGCResult, error) {
	if err := auth.RequireAdmin(actor); err != nil {
		return domain.BlobGCResult{}, err
	}
	return s.runBlobGC(ctx, actor, dryRun, limit)
}

func (s *Service) runBlobGC(ctx context.Context, actor domain.Principal, dryRun bool, limit int) (domain.BlobGCResult, error) {
	if limit <= 0 {
		limit = 500
	}
	limit = min(limit, 2000)

	if !dryRun {
		if recovery, ok := s.retention.(spi.RecoveryStore); ok {
			if err := recovery.ReleaseExpiredRecovery(ctx); err != nil {
				return domain.BlobGCResult{}, err
			}
		}
	}
	orphans, err := s.retention.ListUnreferencedBlobs(ctx, limit)
	if err != nil {
		return domain.BlobGCResult{}, err
	}

	res := domain.BlobGCResult{
		DryRun:        dryRun,
		OrphanedBlobs: int64(len(orphans)),
	}

	var failures error
	if dryRun {
		for _, b := range orphans {
			res.ReclaimedBytes += b.SizeBytes
		}
	} else {
		failures = s.collectTrackedBlobs(ctx, orphans, &res)
	}
	failures = errors.Join(failures, s.sweepUntrackedGenerations(ctx, dryRun, limit, &res))
	outcome := "success"
	if failures != nil {
		outcome = "failed"
	}
	s.emit(ctx, actor, domain.Repository{}, "blob_gc.run", "blob_gc", "global", outcome, blobGCAuditDetail{
		DryRun: dryRun, OrphanedBlobs: res.OrphanedBlobs, DeletedBlobs: res.DeletedBlobs, ReclaimedBytes: res.ReclaimedBytes,
	})
	return res, failures
}

func (s *Service) collectTrackedBlobs(ctx context.Context, orphans []domain.Blob, res *domain.BlobGCResult) error {
	if len(orphans) > 0 && s.resolveBS == nil {
		return domain.Internal("blob store resolver is not configured", nil)
	}

	var failures error
	for _, b := range orphans {
		if err := ctx.Err(); err != nil {
			return errors.Join(failures, err)
		}
		removed := false
		deleted, err := s.retention.CollectBlob(ctx, b, func(ctx context.Context, key string) error {
			bs, err := s.resolveBS(ctx, b.PoolID)
			if err != nil {
				return err
			}
			err = deleteBlobObject(ctx, bs, key)
			removed = err == nil
			return err
		})
		if err != nil {
			failures = errors.Join(failures, fmt.Errorf("blob %s in pool %s: %w", b.ID, b.PoolID, err))
			continue
		}
		if deleted && removed {
			res.DeletedBlobs++
			res.ReclaimedBytes += b.SizeBytes
		}
	}

	return failures
}

func (s *Service) listAllAssets(ctx context.Context, repoID domain.RepoID, prefix string) ([]domain.Asset, error) {
	const pageSize = 200
	var all []domain.Asset
	offset := 0
	var after string
	scanner, ok := s.artifacts.(interface {
		ScanAssetsAfter(context.Context, domain.RepoID, string, string, int) ([]domain.Asset, error)
	})
	for {
		var page []domain.Asset
		var err error
		if ok {
			page, err = scanner.ScanAssetsAfter(ctx, repoID, prefix, after, pageSize)
		} else {
			page, _, err = s.artifacts.ListAssets(ctx, repoID, prefix, pageSize, offset)
		}
		if err != nil {
			return nil, err
		}
		for _, a := range page {
			if prefix != "" && !strings.HasPrefix(a.Path, prefix) {
				continue
			}
			all = append(all, a)
		}
		offset += len(page)
		if len(page) < pageSize {
			break
		}
		after = page[len(page)-1].Path
	}
	return all, nil
}

func ValidatePolicyPatterns(pol domain.RetentionPolicy) error {
	_, err := compileRetentionRules(pol, time.Time{})
	return err
}

func assetTimestamp(a domain.Asset) time.Time {
	if !a.UpdatedAt.IsZero() {
		return a.UpdatedAt
	}
	return a.CreatedAt
}

func (s *Service) emit(ctx context.Context, actor domain.Principal, repo domain.Repository, action, resourceType, resourceID, outcome string, detail any) {
	if s.events == nil {
		return
	}
	var raw json.RawMessage
	if detail != nil {
		raw, _ = json.Marshal(detail)
	}
	s.events.Publish(ctx, (spi.Event{
		Action:       action,
		Actor:        actor.Username,
		ResourceType: resourceType,
		ResourceID:   resourceID,
		Outcome:      outcome,
		RequestID:    auth.RequestIDFrom(ctx),
		Detail:       raw,
		OccurredAt:   s.now().UTC(),
	}).WithRepository(repo))
}
