package retention

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func SupportsFileProtection(registry *spi.FormatRegistry, repo domain.Repository) bool {
	if registry == nil || repo.Type != domain.RepoTypeHosted {
		return false
	}
	d, ok := registry.Get(repo.Format)
	_, semantic := d.(spi.SemanticRetentionPlanner)
	_, grouped := d.(spi.RetentionGuardProvider)
	return ok && (!semantic || grouped)
}

func (s *Service) protectionAccess(ctx context.Context, actor domain.Principal, id domain.RepoID) error {
	if err := auth.RequireAdmin(actor); err != nil {
		return err
	}
	if actor.UserID.IsZero() || !actor.PublishRepoID.IsZero() {
		return domain.Forbidden("identified administrator required")
	}
	repo, err := s.repos.GetRepository(ctx, id)
	if err != nil {
		return err
	}
	if s.semantic == nil || !SupportsFileProtection(s.semantic.Formats(), repo) {
		return domain.InvalidInput("repository does not support file-level retention protection")
	}
	return nil
}

func (s *Service) SetProtection(ctx context.Context, actor domain.Principal, id domain.RepoID, expected time.Time, p domain.RetentionProtection) error {
	if err := s.protectionAccess(ctx, actor, id); err != nil {
		return err
	}
	if p.BuildProtection != "off" && p.BuildProtection != "all" && p.BuildProtection != "promoted" {
		return domain.InvalidInput("invalid build protection mode")
	}
	prefix := p.ProtectedPrefix
	if prefix != "" && (!auth.ValidResourcePath(prefix) || strings.HasPrefix(prefix, "/") || strings.Contains(prefix, "//") || !strings.HasSuffix(prefix, "/") || strings.TrimSpace(prefix) != prefix) {
		return domain.InvalidInput("use a repository-relative directory ending with /")
	}
	store, ok := s.retention.(spi.RetentionProtectionStore)
	if !ok {
		return domain.InvalidState("retention protections unavailable")
	}
	return store.SetRetentionProtection(ctx, id, expected, p)
}

func (s *Service) protectedPaths(ctx context.Context, id domain.RepoID, mode string) (map[string]string, error) {
	store, ok := s.retention.(spi.RetentionGuardStore)
	if !ok {
		return nil, domain.InvalidState("retention guards unavailable")
	}
	return store.ProtectedRetentionPaths(ctx, id, mode)
}

type Condition struct {
	Policy, Outcome string
	Group           int
}

type Explanation struct {
	Held                                 bool
	GuardPath                            string
	Conditions                           []Condition
	Path, Reason, Build, ProtectedPrefix string
	PolicyUpdatedAt, EvaluatedAt         time.Time
	Matches, ProtectedBy, KeptBy         []string
	Groups                               []int
}

func (s *Service) Explain(ctx context.Context, actor domain.Principal, id domain.RepoID, path string) (Explanation, error) {
	var result Explanation
	if err := s.protectionAccess(ctx, actor, id); err != nil {
		return result, err
	}
	if !auth.ValidResourcePath(path) || path == "" || strings.HasPrefix(path, "/") || strings.HasSuffix(path, "/") || strings.Contains(path, "//") {
		return result, domain.InvalidInput("invalid stored asset path")
	}
	pol, err := s.retention.GetRetentionPolicyByRepo(ctx, id)
	if err != nil {
		return result, err
	}
	repo, err := s.repos.GetRepository(ctx, id)
	if err != nil {
		return result, err
	}
	driver, _ := s.semantic.Formats().Get(repo.Format)
	if _, ok := driver.(spi.SemanticRetentionPlanner); ok {
		return s.explainSemantic(ctx, repo, pol, path)
	}
	store, ok := s.retention.(spi.RetentionPreviewStore)
	if !ok {
		return result, domain.InvalidState("retention explanation unavailable")
	}
	now := s.now().UTC().Truncate(time.Microsecond)
	selection, err := compileRetentionRules(pol, now)
	if err != nil {
		return result, err
	}
	next := selection.fileSequence(pol)
	found := errors.New("explanation complete")
	err = store.StreamRetentionAssets(ctx, id, pol.BuildProtection, func(a domain.Asset, build string) error {
		if a.Path != path {
			next(a, build, nil)
			return ctx.Err()
		}
		result = Explanation{Path: path, PolicyUpdatedAt: pol.UpdatedAt, EvaluatedAt: now}
		result.Reason = next(a, build, &result)
		return found
	})
	if errors.Is(err, found) {
		return result, nil
	}
	if err != nil {
		return Explanation{}, err
	}
	return Explanation{}, domain.NotFound("asset not found")
}

// One newest-first sequence is used by synchronous plans, streaming previews
// and single-path explanations. Build and release locks are final vetoes:
// switching on a lock must never make another file eligible for deletion.
func (s retentionSelection) fileSequence(pol domain.RetentionPolicy) func(domain.Asset, string, *Explanation) string {
	remaining := pol.KeepLastVersions
	track := s.newKeepTracker()
	return func(a domain.Asset, build string, detail *Explanation) string {
		protected := s.protected(a)
		locked := pol.ProtectedPrefix != "" && strings.HasPrefix(a.Path, pol.ProtectedPrefix)
		if detail != nil {
			detail.setGuard(build)
			if locked {
				detail.ProtectedPrefix = pol.ProtectedPrefix
			}
			for _, d := range s.bindings {
				if d.ProtectOnly && strings.HasPrefix(a.Path, d.PathPrefix) {
					detail.ProtectedBy = append(detail.ProtectedBy, d.Name)
				}
			}
		}
		if protected && detail == nil {
			return "protected"
		}
		groups, reason := s.groupMatches(a, detail)
		if detail != nil {
			if len(s.bindings) == 0 {
				detail.Groups = groups
			}
			for _, n := range groups {
				if name := s.groups[n-1].policy; name != "" {
					detail.Matches = append(detail.Matches, name)
				}
			}
		}
		if protected {
			if s.protect != nil {
				return "excluded"
			}
			if len(detail.ProtectedBy) == 0 {
				return "outside"
			}
			return "protected"
		}
		if reason == "outside" {
			return reason
		}
		if remaining > 0 {
			remaining--
			return "latest"
		}
		if track([]domain.Asset{a}, detail) {
			return "latest"
		}
		if reason != "candidate" {
			return reason
		}
		if locked {
			return "release"
		}
		if build != "" {
			return build
		}
		return "candidate"
	}
}

func (e *Explanation) setGuard(reason string) {
	e.Held = reason == "hold"
	e.Build = ""
	if !e.Held {
		e.Build = reason
	}
}
