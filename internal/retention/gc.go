package retention

import (
	"context"
	"encoding/json"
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
func (s *Service) RunRepositoryRetention(ctx context.Context, actor domain.Principal, repoID domain.RepoID, dryRun bool) (domain.RetentionRunResult, error) {
	if err := auth.RequireAdmin(actor); err != nil {
		return domain.RetentionRunResult{}, err
	}

	return withMaintenanceLock(ctx, s.locker, "retention:"+repoID.String(), func(ctx context.Context) (domain.RetentionRunResult, error) {
		return s.runRepositoryRetention(ctx, actor, repoID, dryRun)
	})
}

func (s *Service) runRepositoryRetention(ctx context.Context, actor domain.Principal, repoID domain.RepoID, dryRun bool) (domain.RetentionRunResult, error) {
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

	match, err := policyAssetMatcher(pol)
	if err != nil {
		return domain.RetentionRunResult{}, err
	}

	assets, err := s.listAllAssets(ctx, repo.ID, pol.PathPrefix)
	if err != nil {
		return domain.RetentionRunResult{}, err
	}

	evaluated := int64(len(assets))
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

	now := s.now().UTC()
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

	res := domain.RetentionRunResult{
		RepoID:         repo.ID,
		DryRun:         dryRun,
		EvaluatedCount: evaluated,
		DeletedPaths:   make([]string, 0, len(matched)),
	}

	batch, canBatch := s.artifacts.(interface {
		DeleteAssetsIfUnchanged(context.Context, domain.RepoID, []domain.Asset) ([]domain.AssetID, error)
	})
	for group := range slices.Chunk(matched, 256) {
		var removed map[domain.AssetID]bool
		if !dryRun && canBatch {
			ids, err := batch.DeleteAssetsIfUnchanged(ctx, repoID, group)
			if err != nil {
				return res, err
			}
			removed = make(map[domain.AssetID]bool, len(ids))
			for _, id := range ids {
				removed[id] = true
			}
		}
		for _, a := range group {
			if !dryRun {
				if canBatch {
					if !removed[a.ID] {
						continue
					}
				} else {
					ok, err := s.artifacts.DeleteAssetIfUnchanged(ctx, a)
					if err != nil {
						return res, err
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

	if !dryRun {
		if err := s.retention.TouchRetentionPolicyRun(ctx, repo.ID, now); err != nil {
			return res, err
		}
	}

	s.emit(ctx, actor, "retention.run", "repository", repo.ID.String(), "success", retentionAuditDetail{
		RepoName:       repo.Name,
		DryRun:         dryRun,
		EvaluatedCount: res.EvaluatedCount,
		DeletedAssets:  res.DeletedAssets,
		ReclaimedBytes: res.ReclaimedBytes,
	})

	return res, nil
}

// RunBlobGC discovers unreferenced blobs and, when not in dry-run mode, atomically removes
// each unreferenced DB row BEFORE deleting physical bytes from the storage pool so concurrent
// uploads that re-reference the blob are never corrupted.
func (s *Service) RunBlobGC(ctx context.Context, actor domain.Principal, dryRun bool, limit int) (domain.BlobGCResult, error) {
	if err := auth.RequireAdmin(actor); err != nil {
		return domain.BlobGCResult{}, err
	}
	return withMaintenanceLock(ctx, s.locker, "blob_gc:global", func(ctx context.Context) (domain.BlobGCResult, error) {
		return s.runBlobGC(ctx, actor, dryRun, limit)
	})
}

func (s *Service) runBlobGC(ctx context.Context, actor domain.Principal, dryRun bool, limit int) (domain.BlobGCResult, error) {
	if limit <= 0 {
		limit = 500
	}

	orphans, err := s.retention.ListUnreferencedBlobs(ctx, limit)
	if err != nil {
		return domain.BlobGCResult{}, err
	}

	res := domain.BlobGCResult{
		DryRun:        dryRun,
		OrphanedBlobs: int64(len(orphans)),
	}

	if dryRun {
		for _, b := range orphans {
			res.ReclaimedBytes += b.SizeBytes
		}
		s.emit(ctx, actor, "blob_gc.run", "blob_gc", "global", "success", blobGCAuditDetail{
			DryRun:         true,
			OrphanedBlobs:  res.OrphanedBlobs,
			DeletedBlobs:   res.DeletedBlobs,
			ReclaimedBytes: res.ReclaimedBytes,
		})
		return res, nil
	}

	if len(orphans) > 0 && s.resolveBS == nil {
		return res, domain.Internal("blob store resolver is not configured", nil)
	}

	poolStores := make(map[domain.PoolID]spi.BlobStore)
	for _, b := range orphans {
		bs, ok := poolStores[b.PoolID]
		if !ok {
			resolved, err := s.resolveBS(ctx, b.PoolID)
			if err != nil {
				return res, err
			}
			bs = resolved
			poolStores[b.PoolID] = bs
		}

		// Race-safe ordering: atomically delete the DB row ONLY if still unreferenced
		// BEFORE deleting physical bytes from the BlobStore.
		deleted, err := s.retention.DeleteBlobIfUnreferenced(ctx, b.ID)
		if err != nil {
			return res, err
		}
		if !deleted {
			continue
		}

		if err := bs.Delete(ctx, b.SHA256); err != nil {
			return res, domain.StorageError("delete unreferenced blob bytes", err)
		}
		res.DeletedBlobs++
		res.ReclaimedBytes += b.SizeBytes
	}

	s.emit(ctx, actor, "blob_gc.run", "blob_gc", "global", "success", blobGCAuditDetail{
		DryRun:         false,
		OrphanedBlobs:  res.OrphanedBlobs,
		DeletedBlobs:   res.DeletedBlobs,
		ReclaimedBytes: res.ReclaimedBytes,
	})

	return res, nil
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

func (s *Service) emit(ctx context.Context, actor domain.Principal, action, resourceType, resourceID, outcome string, detail any) {
	if s.events == nil {
		return
	}
	var raw json.RawMessage
	if detail != nil {
		raw, _ = json.Marshal(detail)
	}
	s.events.Publish(ctx, spi.Event{
		Action:       action,
		Actor:        actor.Username,
		ResourceType: resourceType,
		ResourceID:   resourceID,
		Outcome:      outcome,
		RequestID:    auth.RequestIDFrom(ctx),
		Detail:       raw,
		OccurredAt:   s.now().UTC(),
	})
}
