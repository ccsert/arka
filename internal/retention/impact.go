package retention

import (
	"context"
	"math"
	"slices"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

// PreviewBindings is advisory. It never saves plans, takes publication locks,
// changes a schedule or calls the binding writer.
func (s *Service) PreviewBindings(ctx context.Context, actor domain.Principal, c domain.RetentionBindingChange) ([]spi.BindingImpact, error) {
	return s.previewBindings(ctx, actor, c, nil)
}

func (s *Service) PreviewBindingJob(ctx context.Context, actor domain.Principal, id domain.AsyncJobID, input spi.BindingImpactRequest) (spi.BindingImpactResult, error) {
	store, ok := s.retention.(spi.BindingImpactStore)
	if !ok {
		return spi.BindingImpactResult{}, domain.InvalidState("binding progress store unavailable")
	}
	change := domain.RetentionBindingChange{DefinitionID: input.DefinitionID, PreviousID: input.PreviousID, Detach: input.Detach, Repositories: input.Repositories}
	rows, err := s.previewBindings(ctx, actor, change, func(n int) error { return store.RecordImpactProgress(ctx, id, n) })
	if err != nil {
		return spi.BindingImpactResult{}, err
	}
	return spi.BindingImpactResult{Completed: len(rows), Items: rows}, nil
}

func (s *Service) previewBindings(ctx context.Context, actor domain.Principal, c domain.RetentionBindingChange, progress func(int) error) ([]spi.BindingImpact, error) {
	if err := auth.RequireAdmin(actor); err != nil {
		return nil, err
	}
	if len(c.Repositories) == 0 || len(c.Repositories) > 100 {
		return nil, domain.InvalidInput("select between 1 and 100 repositories")
	}
	library, ok := s.retention.(spi.RetentionLibrary)
	if !ok {
		return nil, domain.InvalidState("retention library unavailable")
	}
	defs, err := library.ListRetentionDefinitions(ctx)
	if err != nil {
		return nil, err
	}
	index := slices.IndexFunc(defs, func(d domain.RetentionDefinition) bool { return d.ID == c.DefinitionID })
	if index < 0 {
		return nil, domain.NotFound("retention definition not found")
	}
	if defs[index].Archived && !c.Detach {
		return nil, domain.Conflict("restore this archived version before analysis")
	}
	now := s.now().UTC().Truncate(time.Microsecond)
	items := make([]spi.BindingImpact, 0, len(c.Repositories))
	for _, id := range c.Repositories {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		item, err := s.bindingImpact(ctx, id, defs[index], c, now)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
		if progress != nil && len(items) < len(c.Repositories) {
			if err := progress(len(items)); err != nil {
				return nil, err
			}
		}
	}
	return items, nil
}

func (s *Service) bindingImpact(ctx context.Context, id domain.RepoID, def domain.RetentionDefinition, c domain.RetentionBindingChange, now time.Time) (spi.BindingImpact, error) {
	item := spi.BindingImpact{RepoID: id, Status: "ready"}
	var repo domain.Repository
	var current, proposed domain.RetentionPolicy
	var assets []domain.Asset
	var revision int64
	var builds map[string]string
	var streamed bool
	// Pin rules, build references and paths together, release the SQL snapshot
	// before format planners open manifests from object storage.
	err := s.artifacts.WithReadSnapshot(ctx, func(ctx context.Context) error {
		var err error
		repo, err = s.repos.GetRepository(ctx, id)
		if err != nil {
			return err
		}
		if repo.Type != domain.RepoTypeHosted {
			return domain.InvalidInput("shared policies require hosted repositories")
		}
		current, err = s.retention.GetRetentionPolicyByRepo(ctx, id)
		if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
			return err
		}
		if len(current.Bindings) == 0 && current.Enabled {
			item.Status = "activeLocal"
			return nil
		}
		proposed = domain.RetentionPolicy{RepoID: id, Enabled: true, ManualOnly: true, RetentionProtection: current.RetentionProtection}
		var pinned domain.RetentionDefinitionID
		for _, d := range current.Bindings {
			if d.Name == def.Name {
				pinned = d.ID
			} else {
				proposed.Bindings = append(proposed.Bindings, d)
			}
		}
		if c.Detach && pinned != def.ID || !c.Detach && pinned != c.PreviousID {
			item.Status = "stale"
			return nil
		}
		if !c.Detach {
			proposed.Bindings = append(proposed.Bindings, def)
		}
		item.PausesSchedule = current.Schedule != nil
		if stream, ok := s.artifacts.(bindingAssetStream); ok && s.semantic != nil && s.semantic.Formats() != nil {
			driver, found := s.semantic.Formats().Get(repo.Format)
			_, grouped := driver.(spi.SemanticRetentionPlanner)
			if found && !grouped {
				streamed = true
				return streamImpact(ctx, stream, current, proposed, now, &item)
			}
		}
		assets, revision, builds, err = s.semanticSnapshot(ctx, id, "", current.BuildProtection)
		return err
	})
	if err != nil || streamed || item.Status != "ready" {
		return item, err
	}
	assess := func(p domain.RetentionPolicy) (domain.RetentionRunResult, error) {
		if len(p.Bindings) == 0 {
			return domain.RetentionRunResult{}, nil
		}
		e, err := s.evaluateSnapshot(ctx, repo, p, now, slices.Clone(assets), revision, builds, nil)
		return e.result, err
	}
	before, err := assess(current)
	if err != nil {
		return item, err
	}
	after, err := assess(proposed)
	if err != nil {
		return item, err
	}
	item.Before, item.After = before.DeletedAssets, after.DeletedAssets
	item.Bytes, item.Guarded = after.ReclaimedBytes, after.GuardedFiles
	item.Added, item.AddedSample = impactDifference(after.DeletedPaths, before.DeletedPaths)
	item.Removed, item.RemovedSample = impactDifference(before.DeletedPaths, after.DeletedPaths)
	return item, nil
}

func impactDifference(paths, exclude []string) (int64, []string) {
	seen := make(map[string]bool, len(exclude))
	for _, p := range exclude {
		seen[p] = true
	}
	var sample []string
	var count int64
	for _, p := range paths {
		if !seen[p] {
			count++
			if len(sample) < 3 {
				sample = append(sample, p)
			}
		}
	}
	return count, sample
}

type bindingAssetStream interface {
	StreamBindingAssets(context.Context, domain.RepoID, string, func(domain.Asset, string) error) error
}

// Run the two independent keep counters over one newest-first stream.
// Only grouped drivers need the entire catalog to reason about dependencies.
func streamImpact(ctx context.Context, store bindingAssetStream, current, proposed domain.RetentionPolicy, now time.Time, item *spi.BindingImpact) error {
	sequence := func(p domain.RetentionPolicy) (func(domain.Asset, string, *Explanation) string, error) {
		if len(p.Bindings) == 0 {
			return func(domain.Asset, string, *Explanation) string { return "outside" }, nil
		}
		selection, err := compileRetentionRules(p, now)
		if err != nil {
			return nil, err
		}
		return selection.fileSequence(p), nil
	}
	before, err := sequence(current)
	if err != nil {
		return err
	}
	after, err := sequence(proposed)
	if err != nil {
		return err
	}
	return store.StreamBindingAssets(ctx, item.RepoID, current.BuildProtection, func(a domain.Asset, build string) error {
		was := before(a, build, nil) == "candidate"
		reason := after(a, build, nil)
		if was {
			item.Before++
		}
		switch reason {
		case "build", "promoted", "release", "hold":
			item.Guarded++
		case "candidate":
			if a.SizeBytes < 0 || a.SizeBytes > math.MaxInt64-item.Bytes {
				return domain.InvalidState("invalid retention plan size")
			}
			item.Bytes += a.SizeBytes
			item.After++
			if !was {
				item.Added++
				if len(item.AddedSample) < 3 {
					item.AddedSample = append(item.AddedSample, a.Path)
				}
			}
		}
		if was && reason != "candidate" {
			item.Removed++
			if len(item.RemovedSample) < 3 {
				item.RemovedSample = append(item.RemovedSample, a.Path)
			}
		}
		return ctx.Err()
	})
}
