package retention

import (
	"context"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type evaluation struct {
	buildRefs    map[string]string
	scanned      int64
	result       domain.RetentionRunResult
	revision     int64
	deleted      []domain.Asset
	replacements []spi.RetentionReplacement
}

// Evaluate against one catalog revision. Both the generic path and format
// planners use the same fixed clock for a preview and its subsequent replay.
func (s *Service) evaluate(ctx context.Context, repo domain.Repository, pol domain.RetentionPolicy, now time.Time) (evaluation, error) {
	var registry *spi.FormatRegistry
	if s.semantic != nil {
		registry = s.semantic.Formats()
	}
	prefix := ""
	if len(pol.Rules) == 0 && len(pol.Bindings) == 0 {
		var driver spi.FormatDriver
		if registry != nil {
			driver, _ = registry.Get(repo.Format)
		}
		if _, semantic := driver.(spi.SemanticRetentionPlanner); !semantic {
			prefix = pol.PathPrefix
		}
	}
	assets, revision, builds, err := s.semanticSnapshot(ctx, repo.ID, prefix, pol.BuildProtection)
	if err != nil {
		return evaluation{}, err
	}
	return s.evaluateSnapshot(ctx, repo, pol, now, assets, revision, builds, nil)
}

// The caller owns the asset slice. Generic selection may compact and sort it.
func (s *Service) evaluateSnapshot(ctx context.Context, repo domain.Repository, pol domain.RetentionPolicy, now time.Time, assets []domain.Asset, revision int64, builds map[string]string, focus *Explanation) (evaluation, error) {
	var out evaluation
	var registry *spi.FormatRegistry
	var driver spi.FormatDriver
	if s.semantic != nil {
		registry = s.semantic.Formats()
		if registry != nil {
			driver, _ = registry.Get(repo.Format)
		}
	}
	if len(pol.Bindings) > 0 && driver == nil {
		return out, domain.InvalidState("shared retention requires a registered format driver")
	}
	if err := ValidateRuleSupport(pol, repo, spi.RetentionGrouping(registry, repo)); err != nil {
		return out, err
	}
	selection, err := compileRetentionRules(pol, now)
	if err != nil {
		return out, err
	}
	planner, semantic := driver.(spi.SemanticRetentionPlanner)
	combined := len(pol.Rules) > 0 || len(pol.Bindings) > 0

	guarded := len(builds) > 0 || pol.ProtectedPrefix != "" || (pol.BuildProtection != "" && pol.BuildProtection != "off")
	if guarded && !SupportsFileProtection(registry, repo) {
		return out, domain.InvalidState("file protection unsupported for this repository")
	}
	out.buildRefs = builds
	out.revision = revision
	out.scanned = int64(len(assets))
	res := domain.RetentionRunResult{HoldsChecked: true, ProtectionChecked: guarded, RepoID: repo.ID, DryRun: true, DeletedPaths: []string{}}
	if len(pol.Bindings) > 0 {
		res.RepositoryFiles = int64(len(assets))
		for _, d := range pol.Bindings {
			res.Versions = append(res.Versions, d.Name+" v"+strconv.Itoa(d.Version))
		}
	}
	if len(pol.Bindings) > 0 && len(selection.groups) == 0 {
		out.result = res
		return out, nil
	}
	for _, asset := range assets {
		if combined && selection.inScope(asset) || !combined && strings.HasPrefix(asset.Path, pol.PathPrefix) {
			res.EvaluatedCount++
		}
	}
	unmanaged := assets
	if semantic {
		var check func() func([]domain.Asset) bool
		if len(pol.Bindings) > 0 {
			check = selection.newKeepCheck
		}
		var bs spi.BlobStore
		input := spi.RetentionInput{
			RecoveryRoots: func(prefix string) ([]domain.Asset, error) {
				if repo.Type != domain.RepoTypeHosted {
					return nil, nil
				}
				store, ok := s.retention.(spi.RecoveryRootStore)
				if !ok {
					return nil, domain.InvalidState("recovery inventory unavailable")
				}
				return store.RecoveryRoots(ctx, repo.ID, prefix)
			},
			Repository: repo, Assets: assets, KeepLastVersions: pol.KeepLastVersions, Now: now, NewKeepCheck: check,
			Eligible: func(a domain.Asset) bool { return len(selection.matching(a)) > 0 },
			Open: func(ctx context.Context, a domain.Asset) (io.ReadCloser, error) {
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
				return bs.Open(ctx, a.ObjectKey())
			},
		}
		plan, spared, err := planWithGuards(ctx, planner, input, pol, builds, selection, focus)
		if err != nil {
			return out, err
		}
		res.GuardedFiles = spared
		res.Semantic = &plan.Summary
		out.deleted = plan.Delete
		out.replacements = plan.Replacements
		for _, replacement := range out.replacements {
			if selection.protected(domain.Asset{Path: replacement.Path}) {
				return out, domain.Conflict("cleanup would rewrite protected metadata")
			}
		}
		sort.Slice(out.replacements, func(i, j int) bool { return out.replacements[i].Path < out.replacements[j].Path })
		unmanaged = plan.Unmanaged
	}
	files, count := selection.candidates(unmanaged, pol, builds, focus)
	res.GuardedFiles += count
	out.deleted = append(out.deleted, files...)
	if semantic {
		sort.Slice(out.deleted, func(i, j int) bool { return out.deleted[i].Path < out.deleted[j].Path })
	}
	res.Candidates, err = selection.explain(out.deleted)
	if err != nil {
		return out, err
	}
	presentation := spi.PresentationFor(driver)
	for _, a := range out.deleted {
		if presentation.Role(a.Path, a.RoleOverride).IsCompanion() {
			res.CompanionCount++
		}
		res.DeletedPaths = append(res.DeletedPaths, a.Path)
		if a.SizeBytes < 0 || a.SizeBytes > math.MaxInt64-res.ReclaimedBytes {
			return out, domain.InvalidState("invalid retention plan size")
		}
		res.ReclaimedBytes += a.SizeBytes
	}
	res.DeletedAssets = int64(len(out.deleted))
	out.result = res
	return out, nil
}

type semanticSnapshotStore interface {
	WithReadSnapshot(context.Context, func(context.Context) error) error
	RetentionRevision(context.Context, domain.RepoID) (int64, error)
}

func (s *Service) semanticSnapshot(ctx context.Context, repoID domain.RepoID, prefix, mode string) (assets []domain.Asset, revision int64, builds map[string]string, err error) {
	store := s.artifacts
	err = store.WithReadSnapshot(ctx, func(ctx context.Context) error {
		var err error
		revision, err = store.RetentionRevision(ctx, repoID)
		if err != nil {
			return err
		}
		builds, err = s.protectedPaths(ctx, repoID, mode)
		if err != nil {
			return err
		}
		assets, err = s.listAllAssets(ctx, repoID, prefix)
		return err
	})
	return assets, revision, builds, err
}
