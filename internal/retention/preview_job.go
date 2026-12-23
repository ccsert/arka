package retention

import (
	"context"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const previewBatchSize = 512
const inlinePaths = 50

// PreviewJob never creates a confirmation plan. Only the worker holding
// this job's lease can write progress; the queue publishes the final summary.
func (s *Service) PreviewJob(ctx context.Context, actor domain.Principal, job domain.AsyncJob, expected *time.Time) (spi.RetentionPreviewProgress, error) {
	var p spi.RetentionPreviewProgress
	if err := auth.RequireAdmin(actor); err != nil {
		return p, err
	}
	if job.RepoID == nil || job.Kind != domain.JobKindRetentionRun || job.ID.IsZero() {
		return p, domain.InvalidInput("invalid preview job")
	}
	store, ok := s.retention.(spi.RetentionPreviewStore)
	if !ok || s.semantic == nil || s.semantic.Formats() == nil {
		return p, domain.InvalidState("background retention preview unavailable")
	}
	repo, err := s.repos.GetRepository(ctx, *job.RepoID)
	if err != nil {
		return p, err
	}
	pol, err := s.retention.GetRetentionPolicyByRepo(ctx, repo.ID)
	if err != nil {
		return p, err
	}
	if expected != nil && !expected.Equal(pol.UpdatedAt) {
		return p, domain.Conflict("retention policy changed; enqueue a new preview")
	}
	registry := s.semantic.Formats()
	driver, ok := registry.Get(repo.Format)
	if !ok {
		return p, domain.InvalidState("preview requires a registered format")
	}
	if err := ValidateRuleSupport(pol, repo, spi.RetentionGrouping(registry, repo)); err != nil {
		return p, err
	}
	p = spi.RetentionPreviewProgress{Stage: "scanning", DryRun: true, RepoID: repo.ID, PolicyUpdatedAt: pol.UpdatedAt, EvaluatedAt: s.now().UTC().Truncate(time.Microsecond), DeletedPaths: []string{}}
	for _, d := range pol.Bindings {
		p.Versions = append(p.Versions, d.Name+" v"+strconv.Itoa(d.Version))
	}
	_, semantic := driver.(spi.SemanticRetentionPlanner)
	if semantic {
		p.Stage = "planning"
	}
	if err := store.WritePreviewBatch(ctx, job.ID, p, nil, true); err != nil {
		return p, err
	}
	batch := make([]spi.RetentionPreviewItem, 0, previewBatchSize)
	flush := func() error {
		err := store.WritePreviewBatch(ctx, job.ID, p, batch, false)
		batch = batch[:0]
		return err
	}
	presentation := spi.PresentationFor(driver)
	add := func(a domain.Asset, c domain.RetentionCandidate) error {
		if a.SizeBytes < 0 || a.SizeBytes > math.MaxInt64-p.ReclaimedBytes {
			return domain.InvalidState("invalid retention plan size")
		}
		p.ReclaimedBytes += a.SizeBytes
		p.DeletedAssets++
		if presentation.Role(a.Path, a.RoleOverride).IsCompanion() {
			p.CompanionCount++
		}
		if len(p.DeletedPaths) < inlinePaths {
			p.DeletedPaths = append(p.DeletedPaths, c.Path)
		} else {
			p.PathsTruncated = true
		}
		batch = append(batch, spi.RetentionPreviewItem{Candidate: c, SizeBytes: a.SizeBytes})
		return nil
	}
	if semantic {
		// Group and dependency planners must see the entire repository. Reuse
		// the synchronous planner and persist its exact candidates in order.
		e, err := s.evaluate(ctx, repo, pol, p.EvaluatedAt)
		if err != nil {
			return p, err
		}
		p.Stage = "storing"
		p.Scanned = e.scanned
		p.GuardedFiles = e.result.GuardedFiles
		p.EvaluatedCount = e.result.EvaluatedCount
		for i, a := range e.deleted {
			if err := add(a, e.result.Candidates[i]); err != nil {
				return p, err
			}
			if len(batch) == previewBatchSize {
				if err := flush(); err != nil {
					return p, err
				}
			}
		}
	} else {
		selection, err := compileRetentionRules(pol, p.EvaluatedAt)
		if err != nil {
			return p, err
		}
		combined := len(pol.Rules) > 0 || len(pol.Bindings) > 0
		next := selection.fileSequence(pol)
		err = store.StreamRetentionAssets(ctx, repo.ID, pol.BuildProtection, func(a domain.Asset, build string) error {
			p.Scanned++
			scoped := selection.inScope(a)
			if combined && scoped || !combined && strings.HasPrefix(a.Path, pol.PathPrefix) {
				p.EvaluatedCount++
			}
			switch next(a, build, nil) {
			case "build", "promoted", "release", "hold":
				p.GuardedFiles++
			case "candidate":
				explanation, err := selection.explain([]domain.Asset{a})
				if err != nil {
					return err
				}
				if err := add(a, explanation[0]); err != nil {
					return err
				}
			}
			if p.Scanned%previewBatchSize == 0 {
				return flush()
			}
			return ctx.Err()
		})
		if err != nil {
			return p, err
		}
	}
	if err := flush(); err != nil {
		return p, err
	}
	p.Stage = "completed"
	s.auditRetention(ctx, actor, repo, domain.RetentionRunResult{RepoID: repo.ID, DryRun: true, EvaluatedCount: p.EvaluatedCount, DeletedAssets: p.DeletedAssets, ReclaimedBytes: p.ReclaimedBytes})
	return p, nil
}
