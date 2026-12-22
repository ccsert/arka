package retention

import (
	"bytes"
	"context"
	"io"
	"sort"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (s *Service) runSemanticRetention(ctx context.Context, actor domain.Principal, repo domain.Repository, pol domain.RetentionPolicy, planner spi.SemanticRetentionPlanner, dryRun bool) (domain.RetentionRunResult, error) {
	match, err := policyAssetMatcher(pol)
	if err != nil {
		return domain.RetentionRunResult{}, err
	}
	now := s.now().UTC()
	cutoff := now.AddDate(0, 0, -pol.MaxAgeDays)
	positiveRule := pol.KeepLastVersions > 0 || pol.MaxAgeDays > 0 || pol.IncludeRegex != "" || pol.MinSizeBytes > 0
	inScope := func(asset domain.Asset) bool { return strings.HasPrefix(asset.Path, pol.PathPrefix) }
	eligible := func(asset domain.Asset) bool {
		return positiveRule && inScope(asset) && match(asset) && (pol.MaxAgeDays == 0 || assetTimestamp(asset).Before(cutoff))
	}
	var combined retentionSelection
	if len(pol.Rules) > 0 {
		combined, err = compileRetentionRules(pol, now)
		if err != nil {
			return domain.RetentionRunResult{}, err
		}
		inScope = combined.inScope
		eligible = func(asset domain.Asset) bool { return len(combined.matching(asset)) > 0 }
	}
	res := domain.RetentionRunResult{RepoID: repo.ID, DryRun: dryRun, DeletedPaths: []string{}}
	store, versioned := s.artifacts.(semanticSnapshotStore)
	if !versioned && !dryRun {
		return domain.RetentionRunResult{}, domain.InvalidState("versioned retention snapshots are unavailable")
	}
	assets, revision, err := s.semanticSnapshot(ctx, store, repo.ID)
	if err != nil {
		return domain.RetentionRunResult{}, err
	}
	for _, asset := range assets {
		if inScope(asset) {
			res.EvaluatedCount++
		}
	}
	var bs spi.BlobStore
	plan, err := planner.PlanRetention(ctx, spi.RetentionInput{
		Repository: repo, Assets: assets, KeepLastVersions: pol.KeepLastVersions, Now: now,
		Eligible: eligible,
		Open: func(ctx context.Context, asset domain.Asset) (io.ReadCloser, error) {
			if bs == nil {
				if s.resolveBS == nil {
					return nil, domain.InvalidState("retention blob storage is unavailable")
				}
				resolved, err := s.resolveBS(ctx, repo.PoolID)
				if err != nil {
					return nil, err
				}
				bs = resolved
			}
			return bs.Open(ctx, asset.ObjectKey())
		},
	})
	if err != nil {
		return domain.RetentionRunResult{}, err
	}
	res.Semantic = &plan.Summary
	var legacy []domain.Asset
	if len(pol.Rules) > 0 {
		legacy = combined.candidates(plan.Unmanaged, pol.KeepLastVersions, now)
	} else {
		legacy = selectAssetCandidates(plan.Unmanaged, func(a domain.Asset) bool { return inScope(a) && match(a) }, pol, now)
	}
	deleted := append(plan.Delete, legacy...)
	sort.Slice(deleted, func(i, j int) bool { return deleted[i].Path < deleted[j].Path })
	if len(pol.Rules) > 0 {
		res.Candidates, err = combined.explain(deleted)
		if err != nil {
			return domain.RetentionRunResult{}, err
		}
	}
	if dryRun {
		err = s.deleteCandidates(ctx, &res, deleted, true)
	} else if len(deleted) > 0 || len(plan.Replacements) > 0 {
		requests := make([]spi.PutAssetRequest, 0, len(plan.Replacements))
		for _, replacement := range plan.Replacements {
			requests = append(requests, spi.PutAssetRequest{
				Repository: repo, RelPath: replacement.Path, ContentType: replacement.ContentType, Body: bytes.NewReader(replacement.Data),
			})
		}
		err = s.semantic.WithPreparedPublication(ctx, repo.ID, requests, func(ctx context.Context) error {
			current, err := store.RetentionRevision(ctx, repo.ID)
			if err != nil {
				return err
			}
			// New or changed assets can invalidate dependency and shared-layer
			// decisions even when every deletion candidate is unchanged.
			if len(pol.Rules) > 0 {
				if err := s.lockCombinedPolicy(ctx, pol); err != nil {
					return err
				}
			}
			if current != revision {
				return domain.Conflict("repository assets changed during semantic retention")
			}
			return s.deleteCandidates(ctx, &res, deleted, true)
		})
	}
	if err != nil {
		return domain.RetentionRunResult{}, err
	}
	return res, s.finishRetention(ctx, actor, repo, res, now)
}

type semanticSnapshotStore interface {
	WithReadSnapshot(context.Context, func(context.Context) error) error
	RetentionRevision(context.Context, domain.RepoID) (int64, error)
}

func (s *Service) semanticSnapshot(ctx context.Context, store semanticSnapshotStore, repoID domain.RepoID) (assets []domain.Asset, revision int64, err error) {
	if store == nil {
		assets, err = s.listAllAssets(ctx, repoID, "")
		return assets, 0, err
	}
	err = store.WithReadSnapshot(ctx, func(ctx context.Context) error {
		var err error
		revision, err = store.RetentionRevision(ctx, repoID)
		if err != nil {
			return err
		}
		assets, err = s.listAllAssets(ctx, repoID, "")
		return err
	})
	return assets, revision, err
}
