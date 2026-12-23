package retention

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

// Compare two passes over the same immutable inputs. This counts dependent
// files too, and rejects any planner that expands a sweep when guards are added.
func planWithGuards(ctx context.Context, planner spi.SemanticRetentionPlanner, input spi.RetentionInput, pol domain.RetentionPolicy, builds map[string]string, selection retentionSelection, focus *Explanation) (spi.RetentionPlan, int64, error) {
	var guards map[string]string
	if pol.ProtectedPrefix != "" || len(builds) > 0 {
		provider, ok := planner.(spi.RetentionGuardProvider)
		if !ok {
			return spi.RetentionPlan{}, 0, domain.InvalidState("group protection unavailable")
		}
		guards = provider.RetentionGuards(input.Assets, func(path string) bool {
			return builds[path] != "" || pol.ProtectedPrefix != "" && strings.HasPrefix(path, pol.ProtectedPrefix)
		})
	}
	var before map[string]bool
	if len(guards) > 0 {
		original, err := planner.PlanRetention(ctx, input)
		if err != nil {
			return spi.RetentionPlan{}, 0, err
		}
		before = make(map[string]bool, len(original.Delete))
		for _, a := range original.Delete {
			before[a.Path] = true
		}
		eligible := input.Eligible
		input.Protected = func(path string) bool { return guards[path] != "" }
		input.Eligible = func(a domain.Asset) bool { return !input.Protected(a.Path) && eligible(a) }
	}
	if focus != nil {
		// Request the same newest-first counters for each independent sequence
		// while recording which policy kept the queried version.
		input.KeepLastVersions = 0
		input.NewKeepCheck = func() func([]domain.Asset) bool {
			track := selection.newKeepTracker()
			remaining := pol.KeepLastVersions
			return func(group []domain.Asset) bool {
				var detail *Explanation
				for _, a := range group {
					if a.Path == focus.Path {
						detail = focus
						break
					}
				}
				keep := track(group, detail)
				if remaining > 0 {
					remaining--
					keep = true
				}
				if keep && detail != nil {
					detail.Reason = "latest"
				}
				return keep
			}
		}
	}
	plan, err := planner.PlanRetention(ctx, input)
	if err != nil {
		return spi.RetentionPlan{}, 0, err
	}
	for _, a := range plan.Delete {
		if guards[a.Path] != "" || before != nil && !before[a.Path] {
			return spi.RetentionPlan{}, 0, domain.Conflict("cleanup conflicts with a protected unit")
		}
		delete(before, a.Path)
	}
	for _, r := range plan.Replacements {
		if guards[r.Path] != "" || pol.ProtectedPrefix != "" && strings.HasPrefix(r.Path, pol.ProtectedPrefix) {
			return spi.RetentionPlan{}, 0, domain.Conflict("cleanup would rewrite protected metadata")
		}
		if focus != nil && r.Path == focus.Path {
			focus.Reason = "metadata"
		}
	}
	if focus != nil {
		anchor := guards[focus.Path]
		switch {
		case anchor != "" && anchor != focus.Path:
			focus.GuardPath = anchor
			focus.setGuard(builds[anchor])
			if pol.ProtectedPrefix != "" && strings.HasPrefix(anchor, pol.ProtectedPrefix) {
				focus.ProtectedPrefix = pol.ProtectedPrefix
			}
			focus.Reason = "unit"
		case anchor != "" && focus.ProtectedPrefix != "":
			focus.Reason = "release"
		case anchor != "":
			focus.Reason = builds[anchor]
		case before[focus.Path]:
			focus.Reason = "dependency"
		}
	}
	return plan, int64(len(before)), nil
}

func (s *Service) explainSemantic(ctx context.Context, repo domain.Repository, pol domain.RetentionPolicy, path string) (Explanation, error) {
	now := s.now().UTC().Truncate(time.Microsecond)
	result := Explanation{Path: path, PolicyUpdatedAt: pol.UpdatedAt, EvaluatedAt: now}
	assets, revision, builds, err := s.semanticSnapshot(ctx, repo.ID, "", pol.BuildProtection)
	if err != nil {
		return Explanation{}, err
	}
	idx := slices.IndexFunc(assets, func(a domain.Asset) bool { return a.Path == path })
	if idx < 0 {
		return Explanation{}, domain.NotFound("asset not found")
	}
	selection, err := compileRetentionRules(pol, now)
	if err != nil {
		return Explanation{}, err
	}
	// Capture individual conditions without treating the queried asset as
	// the first item of a keep-latest sequence. The planner determines the unit.
	result.Reason = selection.fileSequence(pol)(assets[idx], builds[path], &result)
	result.KeptBy = nil
	if result.Reason == "candidate" || result.Reason == "latest" {
		result.Reason = "format"
	}
	e, err := s.evaluateSnapshot(ctx, repo, pol, now, assets, revision, builds, &result)
	if err != nil {
		return Explanation{}, err
	}
	for _, candidate := range e.result.Candidates {
		if candidate.Path == path {
			result.Reason = "candidate"
			if candidate.Derived {
				result.Reason = "derived"
			}
			break
		}
	}
	return result, nil
}
