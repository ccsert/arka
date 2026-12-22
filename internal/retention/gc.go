package retention

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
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
	DeleteAssetIfUnchanged(context.Context, domain.Asset) (bool, error)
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
	Formats() *spi.FormatRegistry
	WithPreparedPublication(context.Context, domain.RepoID, []spi.PutAssetRequest, func(context.Context) error) error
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
	RepoName       string `json:"repoName"`
	DryRun         bool   `json:"dryRun"`
	EvaluatedCount int64  `json:"evaluatedCount"`
	DeletedAssets  int64  `json:"deletedAssets"`
	ReclaimedBytes int64  `json:"reclaimedBytes"`
}

type blobGCAuditDetail struct {
	DryRun         bool  `json:"dryRun"`
	OrphanedBlobs  int64 `json:"orphanedBlobs"`
	DeletedBlobs   int64 `json:"deletedBlobs"`
	ReclaimedBytes int64 `json:"reclaimedBytes"`
}

// RunRepositoryRetention evaluates a repository's RetentionPolicy, keeping the newest
// KeepLastVersions assets (ordered by UpdatedAt DESC) and removing eligible remaining assets
// older than MaxAgeDays (if MaxAgeDays > 0).
func (s *Service) RunRepositoryRetention(ctx context.Context, actor domain.Principal, repoID domain.RepoID, dryRun bool) (result domain.RetentionRunResult, err error) {
	if err := auth.RequireAdmin(actor); err != nil {
		return domain.RetentionRunResult{}, err
	}

	repo, err := s.repos.GetRepository(ctx, repoID)
	if err != nil {
		return domain.RetentionRunResult{}, err
	}
	pol, err := s.retention.GetRetentionPolicyByRepo(ctx, repo.ID)
	if err != nil {
		return domain.RetentionRunResult{}, err
	}
	if !pol.Enabled && !dryRun {
		return domain.RetentionRunResult{}, domain.InvalidState("retention policy is disabled")
	}
	grouping := domain.RetentionByAsset
	if s.semantic != nil {
		grouping = spi.RetentionGrouping(s.semantic.Formats(), repo)
	}
	if err := ValidateRuleSupport(pol, repo, grouping); err != nil {
		return domain.RetentionRunResult{}, err
	}
	if s.semantic != nil {
		driver, _ := s.semantic.Formats().Get(repo.Format)
		presentation := spi.PresentationFor(driver)
		defer func() {
			for _, path := range result.DeletedPaths {
				if presentation.Role(path, "").IsCompanion() {
					result.CompanionCount++
				}
			}
		}()
		if planner, ok := driver.(spi.SemanticRetentionPlanner); ok {
			return s.runSemanticRetention(auth.WithPrincipal(ctx, actor), actor, repo, pol, planner, dryRun)
		}
	}
	return withMaintenanceLock(ctx, s.locker, "retention:"+repoID.String(), func(ctx context.Context) (domain.RetentionRunResult, error) {
		if len(pol.Rules) > 0 {
			return s.runCombinedAssetRetention(ctx, actor, repo, pol, dryRun)
		}
		return s.runRepositoryRetention(ctx, actor, repo, pol, dryRun)
	})
}

func (s *Service) runRepositoryRetention(ctx context.Context, actor domain.Principal, repo domain.Repository, pol domain.RetentionPolicy, dryRun bool) (domain.RetentionRunResult, error) {
	match, err := policyAssetMatcher(pol)
	if err != nil {
		return domain.RetentionRunResult{}, err
	}

	assets, err := s.listAllAssets(ctx, repo.ID, pol.PathPrefix)
	if err != nil {
		return domain.RetentionRunResult{}, err
	}

	now := s.now().UTC()
	res := domain.RetentionRunResult{RepoID: repo.ID, DryRun: dryRun, EvaluatedCount: int64(len(assets))}
	matched := selectAssetCandidates(assets, match, pol, now)
	res.DeletedPaths = make([]string, 0, len(matched))
	if err := s.deleteCandidates(ctx, &res, matched, false); err != nil {
		return res, err
	}
	return res, s.finishRetention(ctx, actor, repo, res, now)
}

func selectAssetCandidates(assets []domain.Asset, match func(domain.Asset) bool, pol domain.RetentionPolicy, now time.Time) []domain.Asset {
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

	var candidates []domain.Asset
	if pol.KeepLastVersions > 0 {
		if len(assets) > pol.KeepLastVersions {
			candidates = assets[pol.KeepLastVersions:]
		}
	} else {
		candidates = assets
	}

	var matched []domain.Asset
	switch {
	case pol.MaxAgeDays > 0:
		cutoff := now.AddDate(0, 0, -pol.MaxAgeDays)
		for _, a := range candidates {
			if assetTimestamp(a).Before(cutoff) {
				matched = append(matched, a)
			}
		}
	case pol.KeepLastVersions > 0 || pol.IncludeRegex != "" || pol.MinSizeBytes > 0:
		matched = candidates
	default:
		// A policy without a positive selection rule leaves assets in place.
	}

	return matched
}

func (s *Service) deleteCandidates(ctx context.Context, res *domain.RetentionRunResult, matched []domain.Asset, atomic bool) error {
	batch, canBatch := s.artifacts.(interface {
		DeleteAssetsIfUnchanged(context.Context, domain.RepoID, []domain.Asset) ([]domain.AssetID, error)
	})
	if atomic && !res.DryRun && !canBatch {
		return domain.InvalidState("atomic retention asset deletion is unavailable")
	}
	for group := range slices.Chunk(matched, 256) {
		var removed map[domain.AssetID]bool
		if !res.DryRun && canBatch {
			ids, err := batch.DeleteAssetsIfUnchanged(ctx, res.RepoID, group)
			if err != nil {
				return err
			}
			if atomic && len(ids) != len(group) {
				return domain.Conflict("repository assets changed during semantic retention")
			}
			removed = make(map[domain.AssetID]bool, len(ids))
			for _, id := range ids {
				removed[id] = true
			}
		}
		for _, a := range group {
			if !res.DryRun {
				if canBatch {
					if !removed[a.ID] {
						continue
					}
				} else {
					ok, err := s.artifacts.DeleteAssetIfUnchanged(ctx, a)
					if err != nil {
						return err
					}
					if !ok {
						continue
					}
				}
			}
			res.DeletedAssets++
			res.ReclaimedBytes += a.SizeBytes
			res.DeletedPaths = append(res.DeletedPaths, a.Path)
		}
	}
	return nil
}

func (s *Service) finishRetention(ctx context.Context, actor domain.Principal, repo domain.Repository, res domain.RetentionRunResult, now time.Time) error {
	if !res.DryRun {
		if err := s.retention.TouchRetentionPolicyRun(ctx, repo.ID, now); err != nil {
			return err
		}
	}

	s.emit(ctx, actor, repo, "retention.run", "repository", repo.ID.String(), "success", retentionAuditDetail{
		RepoName:       repo.Name,
		DryRun:         res.DryRun,
		EvaluatedCount: res.EvaluatedCount,
		DeletedAssets:  res.DeletedAssets,
		ReclaimedBytes: res.ReclaimedBytes,
	})

	return nil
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
		deleted, err := s.retention.CollectBlob(ctx, b, func(ctx context.Context, key string) error {
			bs, err := s.resolveBS(ctx, b.PoolID)
			if err != nil {
				return err
			}
			return deleteBlobObject(ctx, bs, key)
		})
		if err != nil {
			failures = errors.Join(failures, fmt.Errorf("blob %s in pool %s: %w", b.ID, b.PoolID, err))
			continue
		}
		if deleted {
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
	if len(pol.Rules) > 0 {
		_, err := compileRetentionRules(pol, time.Time{})
		return err
	}
	_, err := policyAssetMatcher(pol)
	return err
}

func policyAssetMatcher(pol domain.RetentionPolicy) (func(domain.Asset) bool, error) {
	if pol.MinSizeBytes < 0 {
		return nil, domain.InvalidInput("minSizeBytes must be non-negative")
	}
	include, err := regexp.Compile(pol.IncludeRegex)
	if err != nil {
		return nil, domain.InvalidInput("includeRegex is invalid: " + err.Error())
	}
	exclude, err := regexp.Compile(pol.ExcludeRegex)
	if err != nil {
		return nil, domain.InvalidInput("excludeRegex is invalid: " + err.Error())
	}
	return func(a domain.Asset) bool {
		return a.SizeBytes >= pol.MinSizeBytes &&
			(pol.IncludeRegex == "" || include.MatchString(a.Path)) &&
			(pol.ExcludeRegex == "" || !exclude.MatchString(a.Path))
	}, nil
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
