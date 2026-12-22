package retention

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

type retentionSelection struct {
	bindings []domain.RetentionDefinition
	protect  *regexp.Regexp
	groups   []selectionGroup
}
type selectionGroup struct {
	policy                string
	scope                 func(domain.Asset) bool
	ageCutoff, idleCutoff time.Time
}

func compileRetentionRules(pol domain.RetentionPolicy, now time.Time) (retentionSelection, error) {
	var out retentionSelection
	if len(pol.Bindings) > 0 {
		out.bindings = pol.Bindings
		for _, binding := range pol.Bindings {
			if binding.ProtectOnly {
				continue
			}
			if binding.KeepLatest < 0 || binding.MaxAgeDays < 0 || binding.MaxAgeDays == 0 && binding.KeepLatest == 0 {
				return out, domain.InvalidState("shared cleanup definition has no limits")
			}
			g := selectionGroup{scope: func(a domain.Asset) bool { return strings.HasPrefix(a.Path, binding.PathPrefix) }, policy: binding.Name}
			if binding.MaxAgeDays > 0 {
				g.ageCutoff = now.AddDate(0, 0, -binding.MaxAgeDays)
			}
			out.groups = append(out.groups, g)
		}
		return out, nil
	}
	if pol.KeepLastVersions < 0 {
		return out, domain.InvalidInput("negative retention count")
	}
	if pol.ExcludeRegex != "" {
		p, err := regexp.Compile(pol.ExcludeRegex)
		if err != nil {
			return out, domain.InvalidInput("excludeRegex is invalid: " + err.Error())
		}
		out.protect = p
	}
	if len(pol.Rules) > 8 {
		return out, domain.InvalidInput("at most eight additional cleanup groups are allowed")
	}
	rules := append([]domain.RetentionRule{{PathPrefix: pol.PathPrefix, IncludeRegex: pol.IncludeRegex, MaxAgeDays: pol.MaxAgeDays, MinSizeBytes: pol.MinSizeBytes}}, pol.Rules...)
	for i, r := range rules {
		include, err := regexp.Compile(r.IncludeRegex)
		if err != nil {
			return out, domain.InvalidInput("cleanup group includeRegex is invalid: " + err.Error())
		}
		if r.MaxAgeDays < 0 || r.IdleDays < 0 || r.MinSizeBytes < 0 || (i > 0 && (r.MaxAgeDays > 3650 || r.IdleDays > 3650)) {
			return out, domain.InvalidInput("cleanup group limits are invalid")
		}
		positive := r.IncludeRegex != "" || r.MinSizeBytes > 0 || r.MaxAgeDays > 0 || r.IdleDays > 0
		if i > 0 && !positive && r.PathPrefix == "" {
			return out, domain.InvalidInput("an additional cleanup group needs at least one condition")
		}
		if !positive && pol.KeepLastVersions == 0 && r.PathPrefix != "" {
			return out, domain.InvalidInput("a path prefix alone is not a cleanup condition")
		}
		if i == 0 && !positive && pol.KeepLastVersions == 0 {
			out.groups = append(out.groups, selectionGroup{scope: func(domain.Asset) bool { return false }})
			continue
		}
		g := selectionGroup{scope: func(a domain.Asset) bool {
			return strings.HasPrefix(a.Path, r.PathPrefix) && a.SizeBytes >= r.MinSizeBytes && (r.IncludeRegex == "" || include.MatchString(a.Path))
		}}
		if r.MaxAgeDays > 0 {
			g.ageCutoff = now.AddDate(0, 0, -r.MaxAgeDays)
		}
		if r.IdleDays > 0 {
			g.idleCutoff = now.AddDate(0, 0, -r.IdleDays)
		}
		out.groups = append(out.groups, g)
	}
	return out, nil
}

func (s retentionSelection) protected(a domain.Asset) bool {
	if len(s.bindings) > 0 && len(s.groups) == 0 {
		return true
	}
	for _, d := range s.bindings {
		if d.ProtectOnly && strings.HasPrefix(a.Path, d.PathPrefix) {
			return true
		}
	}
	return s.protect != nil && s.protect.MatchString(a.Path)
}

func (s retentionSelection) inScope(a domain.Asset) bool {
	if s.protected(a) {
		return false
	}
	for _, g := range s.groups {
		if g.scope(a) {
			return true
		}
	}
	return false
}

func (s retentionSelection) matching(a domain.Asset) []int {
	if s.protected(a) {
		return nil
	}
	var matched []int
	for i, g := range s.groups {
		if !g.scope(a) || (!g.ageCutoff.IsZero() && !assetTimestamp(a).Before(g.ageCutoff)) {
			continue
		}
		if !g.idleCutoff.IsZero() {
			// Missing telemetry is not proof of inactivity. Also protect recently
			// updated/re-imported bytes even when an old download time remains.
			if a.LastDownloadedAt == nil || !a.LastDownloadedAt.Before(g.idleCutoff) || !assetTimestamp(a).Before(g.idleCutoff) {
				continue
			}
		}
		matched = append(matched, i+1)
	}
	return matched
}

func (s retentionSelection) candidates(assets []domain.Asset, keep int) []domain.Asset {
	scoped := selectAssetCandidates(assets, s.inScope, keep)
	protected := s.newKeepCheck()
	var out []domain.Asset
	for _, a := range scoped {
		if !protected([]domain.Asset{a}) && len(s.matching(a)) > 0 {
			out = append(out, a)
		}
	}
	return out
}

func (s retentionSelection) explain(assets []domain.Asset) ([]domain.RetentionCandidate, error) {
	var out []domain.RetentionCandidate
	for _, a := range assets {
		if s.protected(a) {
			// A derived deletion cannot override the explicit protection rule.
			return nil, domain.Conflict("cleanup would remove a format dependency covered by the protection rule")
		}
		groups := s.matching(a)
		candidate := domain.RetentionCandidate{Path: a.Path, RuleGroups: groups, Derived: len(groups) == 0}
		if len(s.bindings) > 0 {
			for _, number := range groups {
				candidate.Policies = append(candidate.Policies, s.groups[number-1].policy)
			}
			candidate.RuleGroups = nil
		}
		out = append(out, candidate)
	}
	return out, nil
}

func ValidateRuleSupport(pol domain.RetentionPolicy, repo domain.Repository, grouping domain.RetentionGrouping) error {
	if repo.Type == domain.RepoTypeGroup {
		return domain.InvalidInput("configure retention on individual repositories, not a group")
	}
	if len(pol.Rules) == 0 && len(pol.Bindings) == 0 {
		return nil
	}
	if repo.Type != domain.RepoTypeHosted {
		return domain.InvalidInput("combined cleanup rules require a hosted repository")
	}
	for _, rule := range pol.Rules {
		if rule.IdleDays > 0 && grouping != domain.RetentionByAsset {
			return domain.InvalidInput("last-download cleanup is unavailable for grouped builds and image digests")
		}
	}
	return nil
}

func (s *Service) lockPolicy(ctx context.Context, p domain.RetentionPolicy) error {
	store, ok := s.retention.(interface {
		LockRetentionPolicyRevision(context.Context, domain.RepoID, time.Time) error
	})
	if !ok {
		return domain.InvalidState("retention policy locking is unavailable")
	}
	return store.LockRetentionPolicyRevision(ctx, p.RepoID, p.UpdatedAt)
}

// Each call allocates counters for one newest-first sequence. A protected
// version cannot consume another policy's floor without also counting in its
// own scope, so every matching policy advances even if an earlier one keeps it.
func (s retentionSelection) newKeepCheck() func([]domain.Asset) bool {
	remaining := make([]int, len(s.bindings))
	for i, d := range s.bindings {
		remaining[i] = d.KeepLatest
	}
	return func(group []domain.Asset) bool {
		keep := false
		for i, d := range s.bindings {
			if d.ProtectOnly || remaining[i] <= 0 {
				continue
			}
			for _, a := range group {
				if strings.HasPrefix(a.Path, d.PathPrefix) && !s.protected(a) {
					remaining[i]--
					keep = true
					break
				}
			}
		}
		return keep
	}
}
