package retention

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"slices"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const planLifetime = 15 * time.Minute

// Bind the exact deletion targets, activity, and driver-generated metadata. The
// repository revision also covers changes to assets outside the selected set.
func (e evaluation) fingerprint() ([]byte, error) {
	digest := sha256.New()
	enc := json.NewEncoder(digest)
	for _, a := range e.deleted {
		target := struct {
			ID           domain.AssetID
			Blob         domain.BlobID
			Path, SHA256 string
			Size         int64
			Updated      int64
			LastDownload *int64
		}{a.ID, a.BlobID, a.Path, a.SHA256, a.SizeBytes, a.UpdatedAt.UnixMicro(), nil}
		if a.LastDownloadedAt != nil {
			t := a.LastDownloadedAt.UnixMicro()
			target.LastDownload = &t
		}
		if err := enc.Encode(target); err != nil {
			return nil, err
		}
	}
	if err := enc.Encode(e.replacements); err != nil {
		return nil, err
	}
	return digest.Sum(nil), nil
}

func (s *Service) Preview(ctx context.Context, actor domain.Principal, id domain.RepoID, draft *domain.RetentionPolicy, expected *time.Time) (domain.RetentionRunResult, error) {
	return s.preview(ctx, actor, id, draft, expected, domain.RetentionPlanID{})
}

func (s *Service) preview(ctx context.Context, actor domain.Principal, id domain.RepoID, draft *domain.RetentionPolicy, expected *time.Time, scheduledID domain.RetentionPlanID) (domain.RetentionRunResult, error) {
	var empty domain.RetentionRunResult
	if err := auth.RequireAdmin(actor); err != nil {
		return empty, err
	}
	repo, err := s.repos.GetRepository(ctx, id)
	if err != nil {
		return empty, err
	}
	var pol domain.RetentionPolicy
	if draft != nil {
		pol = *draft
		pol.RepoID = id
		saved, err := s.retention.GetRetentionPolicyByRepo(ctx, id)
		if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
			return empty, err
		}
		pol.RetentionProtection = saved.RetentionProtection
	} else {
		pol, err = s.retention.GetRetentionPolicyByRepo(ctx, id)
		if err != nil {
			return empty, err
		}
		if expected != nil && !pol.UpdatedAt.Equal(*expected) {
			return empty, domain.Conflict("retention policy changed; reload before previewing")
		}
	}
	if !scheduledID.IsZero() && (!pol.Enabled || pol.ManualOnly) {
		return empty, domain.Conflict("retention policy is disabled")
	}
	now := s.now().UTC().Truncate(time.Microsecond)
	e, err := s.evaluate(ctx, repo, pol, now)
	if err != nil {
		return empty, err
	}
	// Queued dry runs and drafts are informative only. Only a saved, enabled
	// policy can produce a receipt authorizing a subsequent manual execution.
	if draft == nil && pol.Enabled && (!actor.UserID.IsZero() || !scheduledID.IsZero()) {
		store, ok := s.retention.(spi.RetentionPlanStore)
		if !ok || s.semantic == nil {
			return empty, domain.InvalidState("retention planning is unavailable")
		}
		fingerprint, err := e.fingerprint()
		if err != nil {
			return empty, err
		}
		plan := domain.RetentionRunPlan{ID: scheduledID, ActorID: actor.UserID, RepoID: id, PolicyID: pol.ID, PolicyUpdatedAt: pol.UpdatedAt,
			Revision: e.revision, EvaluatedAt: now, ExpiresAt: now.Add(planLifetime), Fingerprint: fingerprint}
		if !scheduledID.IsZero() && len(pol.Bindings) > 0 {
			if !repo.Online || pol.Schedule == nil || pol.ScheduledJob.UUID != scheduledID.UUID {
				return empty, domain.Conflict("shared retention job is no longer active")
			}
			loc, err := pol.Schedule.Location()
			if err != nil {
				return empty, err
			}
			local := now.In(loc)
			if local.Hour() != pol.Schedule.Hour {
				return empty, domain.Conflict("outside the shared retention window")
			}
			end := now.Truncate(time.Second).Add(time.Hour - time.Duration(local.Minute())*time.Minute - time.Duration(local.Second())*time.Second)
			if end.Before(plan.ExpiresAt) {
				plan.ExpiresAt = end
			}
			if reason := pol.Schedule.Excess(e.result); reason != "" {
				e.result.Limit = pol.Schedule
				e.result.BlockedBy = reason
				plan.Result = &e.result
			}
		}
		if plan.ID.IsZero() {
			plan.ID = domain.NewRetentionPlanID()
		}
		if err := store.SaveRetentionPlan(ctx, plan); err != nil {
			return empty, err
		}
		e.result.PlanID = plan.ID
		e.result.ExpiresAt = &plan.ExpiresAt
	}
	s.auditRetention(ctx, actor, repo, e.result)
	return e.result, nil
}

func (s *Service) Execute(ctx context.Context, actor domain.Principal, id domain.RepoID, planID domain.RetentionPlanID) (domain.RetentionRunResult, error) {
	if err := auth.RequireAdmin(actor); err != nil {
		return domain.RetentionRunResult{}, err
	}
	if actor.UserID.IsZero() {
		return domain.RetentionRunResult{}, domain.Forbidden("identified administrator required")
	}
	if planID.IsZero() {
		return domain.RetentionRunResult{}, domain.Conflict("preview the saved retention policy and supply planId")
	}
	return s.execute(ctx, actor, id, planID)
}

// RunScheduled pins retries to the original job. Unversioned legacy jobs and
// attempts to replay a job after its scheduling window fail closed.
func (s *Service) RunScheduled(ctx context.Context, actor domain.Principal, job domain.AsyncJob, version time.Time) (domain.RetentionRunResult, error) {
	var empty domain.RetentionRunResult
	if err := auth.RequireAdmin(actor); err != nil {
		return empty, err
	}
	if !actor.UserID.IsZero() || job.Kind != domain.JobKindRetentionRun || job.ID.IsZero() || job.RepoID == nil || job.CreatedBy != "system" || version.IsZero() || !s.now().Before(job.CreatedAt.Add(planLifetime)) {
		return empty, domain.Conflict("retention job expired or missing scheduled policy revision")
	}
	store, ok := s.retention.(spi.RetentionPlanStore)
	if !ok {
		return empty, domain.InvalidState("retention planning is unavailable")
	}
	planID := domain.RetentionPlanID{UUID: job.ID.UUID}
	_, err := store.LoadRetentionPlan(ctx, planID, *job.RepoID, actor.UserID)
	if domain.IsCode(err, domain.ErrCodeNotFound) {
		_, err = s.preview(ctx, actor, *job.RepoID, nil, &version, planID)
	}
	if err != nil {
		return empty, err
	}
	return s.execute(ctx, actor, *job.RepoID, planID)
}

func (s *Service) execute(ctx context.Context, actor domain.Principal, id domain.RepoID, planID domain.RetentionPlanID) (domain.RetentionRunResult, error) {
	return withMaintenanceLock(ctx, s.locker, "retention:"+id.String(), func(ctx context.Context) (domain.RetentionRunResult, error) {
		return s.commit(ctx, actor, id, planID)
	})
}

func (s *Service) commit(ctx context.Context, actor domain.Principal, id domain.RepoID, planID domain.RetentionPlanID) (domain.RetentionRunResult, error) {
	var empty domain.RetentionRunResult
	store, ok := s.retention.(spi.RetentionPlanStore)
	if !ok || s.semantic == nil {
		return empty, domain.InvalidState("retention planning is unavailable")
	}
	plan, err := store.LoadRetentionPlan(ctx, planID, id, actor.UserID)
	if domain.IsCode(err, domain.ErrCodeNotFound) {
		return empty, domain.Conflict("unknown retention plan; preview again")
	}
	if err != nil {
		return empty, err
	}
	if plan.Result != nil {
		if plan.Result.BlockedBy != "" {
			return empty, domain.Conflict("automatic retention exceeded " + plan.Result.BlockedBy + " limit; nothing deleted, review manually")
		}
		return *plan.Result, nil
	}
	if !s.now().Before(plan.ExpiresAt) {
		return empty, domain.Conflict("retention plan expired; preview again")
	}
	pol, err := s.retention.GetRetentionPolicyByRepo(ctx, id)
	if err != nil {
		return empty, err
	}
	if !pol.Enabled || (actor.UserID.IsZero() && pol.ManualOnly) || plan.PolicyID != pol.ID || !pol.UpdatedAt.Equal(plan.PolicyUpdatedAt) {
		return empty, domain.Conflict("retention policy changed; preview again")
	}
	repo, err := s.repos.GetRepository(ctx, id)
	if err != nil {
		return empty, err
	}
	e, err := s.evaluate(ctx, repo, pol, plan.EvaluatedAt)
	if err != nil {
		return empty, err
	}
	fingerprint, err := e.fingerprint()
	if err != nil {
		return empty, err
	}
	if e.revision != plan.Revision || !bytes.Equal(fingerprint, plan.Fingerprint) {
		return empty, domain.Conflict("retention candidates changed; preview again")
	}
	result := e.result
	if actor.UserID.IsZero() && len(pol.Bindings) > 0 {
		if !repo.Online || pol.Schedule == nil || pol.ScheduledJob.UUID != plan.ID.UUID || pol.Schedule.Excess(result) != "" {
			return empty, domain.Conflict("shared retention authorization or budget changed")
		}
		result.Limit = pol.Schedule
	}
	result.DryRun = false
	result.PlanID = plan.ID
	result.ExpiresAt = &plan.ExpiresAt
	requests := make([]spi.PutAssetRequest, 0, len(e.replacements))
	for _, r := range e.replacements {
		if pol.RecoveryDays > 0 && len(e.deleted) > 0 {
			sum := sha256.Sum256(r.Data)
			result.RecoveryMetadata = append(result.RecoveryMetadata, domain.RecoveryMetadata{Path: r.Path, SHA256: hex.EncodeToString(sum[:])})
		}
		requests = append(requests, spi.PutAssetRequest{Repository: repo, RelPath: r.Path, ContentType: r.ContentType, Body: bytes.NewReader(r.Data)})
	}
	err = s.semantic.WithPreparedPublication(auth.WithPrincipal(ctx, actor), id, requests, func(tx context.Context) error {
		if err := s.lockPolicy(tx, pol); err != nil {
			return err
		}
		current, err := s.artifacts.RetentionRevision(tx, id)
		if err != nil {
			return err
		}
		if current != plan.Revision {
			return domain.Conflict("repository changed during retention; preview again")
		}
		// A repository can go offline while the driver evaluates the plan.
		// Online changes do not advance the asset revision. Read the row
		// again under the publication lock before any scheduled deletion.
		if plan.ActorID.IsZero() && len(pol.Bindings) > 0 {
			locked, err := s.repos.GetRepository(tx, id)
			if err != nil {
				return err
			}
			if !locked.Online {
				return domain.Conflict("repository went offline during scheduled retention")
			}
		}
		// Recheck interactive credentials after potentially long driver planning.
		// Only the scheduler can create and consume a plan with the system actor.
		if !plan.ActorID.IsZero() {
			if err := s.semantic.RecheckAdmin(tx, actor); err != nil {
				return err
			}
		}
		// Build creation and promotion lock the same repository row. Recheck
		// under the publication lock after planning and before the first write.
		if result.ProtectionChecked && (len(e.deleted) > 0 || len(e.replacements) > 0) {
			refs, err := s.protectedPaths(tx, id, pol.BuildProtection)
			if err != nil {
				return err
			}
			// A new reference on a sibling can pin a whole unit or prevent
			// a metadata rewrite even if that sibling was never a candidate.
			if result.Semantic != nil && !maps.Equal(refs, e.buildRefs) {
				return domain.Conflict("group protection changed; preview again")
			}
			for _, a := range e.deleted {
				if refs[a.Path] != "" {
					return domain.Conflict("build protection changed; preview again")
				}
			}
		}
		if pol.RecoveryDays > 0 && len(e.deleted) > 0 {
			recovery, ok := s.retention.(spi.RecoveryStore)
			if s.semantic.Formats() == nil {
				return domain.InvalidState("format registry unavailable")
			}
			driver, found := s.semantic.Formats().Get(repo.Format)
			if !ok || !found || !driver.Descriptor().Capabilities.RetentionRecovery || repo.Type != domain.RepoTypeHosted {
				return domain.InvalidState("repository recovery is unavailable")
			}
			if err := recovery.HoldRetentionFiles(tx, plan, e.deleted, pol.RecoveryDays); err != nil {
				return err
			}
		}
		files, size, err := store.RetentionUsage(tx, id)
		if err != nil {
			return err
		}
		result.Inventory = &domain.RetentionInventory{BeforeFiles: files, BeforeBytes: size}
		for group := range slices.Chunk(e.deleted, 256) {
			ids, err := s.artifacts.DeleteAssetsIfUnchanged(tx, id, group)
			if err != nil {
				return err
			}
			if len(ids) != len(group) {
				return domain.Conflict("retention candidates changed; preview again")
			}
		}
		return nil
	}, func(tx context.Context) error {
		files, size, err := store.RetentionUsage(tx, id)
		if err != nil {
			return err
		}
		result.Inventory.AfterFiles, result.Inventory.AfterBytes = files, size
		return store.CompleteRetentionPlan(tx, plan, result)
	})
	if err != nil {
		return empty, err
	}
	s.auditRetention(ctx, actor, repo, result)
	return result, nil
}
