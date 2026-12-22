package retention

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

type retentionSelection struct {
	protect *regexp.Regexp
	groups  []selectionGroup
}
type selectionGroup struct {
	scope                 func(domain.Asset) bool
	ageCutoff, idleCutoff time.Time
}

func compileRetentionRules(pol domain.RetentionPolicy, now time.Time) (retentionSelection, error) {
	var out retentionSelection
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

func (s retentionSelection) candidates(assets []domain.Asset, keep int, now time.Time) []domain.Asset {
	scoped := selectAssetCandidates(assets, s.inScope, domain.RetentionPolicy{KeepLastVersions: keep, IncludeRegex: "."}, now)
	var out []domain.Asset
	for _, a := range scoped {
		if len(s.matching(a)) > 0 {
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
		out = append(out, domain.RetentionCandidate{Path: a.Path, RuleGroups: groups, Derived: len(groups) == 0})
	}
	return out, nil
}

func ValidateRuleSupport(pol domain.RetentionPolicy, repo domain.Repository, grouping domain.RetentionGrouping) error {
	if len(pol.Rules) == 0 {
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

func (s *Service) runCombinedAssetRetention(ctx context.Context, actor domain.Principal, repo domain.Repository, pol domain.RetentionPolicy, dryRun bool) (domain.RetentionRunResult, error) {
	res := domain.RetentionRunResult{RepoID: repo.ID, DryRun: dryRun, DeletedPaths: []string{}}
	now := s.now().UTC()
	selection, err := compileRetentionRules(pol, now)
	if err != nil {
		return res, err
	}
	store, versioned := s.artifacts.(semanticSnapshotStore)
	if !dryRun && (!versioned || s.semantic == nil) {
		return res, domain.InvalidState("versioned cleanup snapshots are unavailable")
	}
	assets, rev, err := s.semanticSnapshot(ctx, store, repo.ID)
	if err != nil {
		return res, err
	}
	for _, a := range assets {
		if selection.inScope(a) {
			res.EvaluatedCount++
		}
	}
	matched := selection.candidates(assets, pol.KeepLastVersions, now)
	res.Candidates, err = selection.explain(matched)
	if err != nil {
		return res, err
	}
	if dryRun {
		err = s.deleteCandidates(ctx, &res, matched, true)
	} else if len(matched) > 0 {
		err = s.semantic.WithPreparedPublication(ctx, repo.ID, nil, func(ctx context.Context) error {
			current, err := store.RetentionRevision(ctx, repo.ID)
			if err != nil {
				return err
			}
			if err := s.lockCombinedPolicy(ctx, pol); err != nil {
				return err
			}
			if current != rev {
				return domain.Conflict("repository assets changed during retention")
			}
			return s.deleteCandidates(ctx, &res, matched, true)
		})
	}
	if err != nil {
		return domain.RetentionRunResult{}, err
	}
	return res, s.finishRetention(ctx, actor, repo, res, now)
}

func (s *Service) lockCombinedPolicy(ctx context.Context, p domain.RetentionPolicy) error {
	store, ok := s.retention.(interface {
		LockRetentionPolicyRevision(context.Context, domain.RepoID, time.Time) error
	})
	if !ok {
		return domain.InvalidState("retention policy locking is unavailable")
	}
	return store.LockRetentionPolicyRevision(ctx, p.RepoID, p.UpdatedAt)
}
