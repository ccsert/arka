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
	res := domain.RetentionRunResult{RepoID: repo.ID, DryRun: dryRun, DeletedPaths: []string{}}
	planAndApply := func(ctx context.Context) error {
		assets, err := s.listAllAssets(ctx, repo.ID, "")
		if err != nil {
			return err
		}
		for _, asset := range assets {
			if inScope(asset) {
				res.EvaluatedCount++
			}
		}
		var bs spi.BlobStore
		plan, err := planner.PlanRetention(ctx, spi.RetentionInput{
			Repository: repo, Assets: assets, KeepLastVersions: pol.KeepLastVersions, Now: now,
			Eligible: func(asset domain.Asset) bool {
				return positiveRule && inScope(asset) && match(asset) && (pol.MaxAgeDays == 0 || assetTimestamp(asset).Before(cutoff))
			},
			Open: func(ctx context.Context, asset domain.Asset) (io.ReadCloser, error) {
				if bs == nil {
					if s.resolveBS == nil {
						return nil, domain.InvalidState("retention blob storage is unavailable")
					}
					bs, err = s.resolveBS(ctx, repo.PoolID)
					if err != nil {
						return nil, err
					}
				}
				return bs.Open(ctx, asset.ObjectKey())
			},
		})
		if err != nil {
			return err
		}
		res.Semantic = &plan.Summary
		legacy := selectAssetCandidates(plan.Unmanaged, func(a domain.Asset) bool { return inScope(a) && match(a) }, pol, now)
		deleted := append(plan.Delete, legacy...)
		sort.Slice(deleted, func(i, j int) bool { return deleted[i].Path < deleted[j].Path })
		if err := s.deleteCandidates(ctx, &res, deleted, true); err != nil || dryRun {
			return err
		}
		for _, replacement := range plan.Replacements {
			if _, err := s.semantic.PutAsset(ctx, spi.PutAssetRequest{
				Repository: repo, RelPath: replacement.Path, ContentType: replacement.ContentType, Body: bytes.NewReader(replacement.Data),
			}); err != nil {
				return err
			}
		}
		return nil
	}
	if dryRun {
		err = planAndApply(ctx)
	} else {
		// The store serializes this plan and all changes with concurrent publishers.
		err = s.semantic.WithPublication(ctx, repo.ID, planAndApply)
	}
	if err != nil {
		return domain.RetentionRunResult{}, err
	}
	return res, s.finishRetention(ctx, actor, repo, res, now)
}
