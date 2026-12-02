package core

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (k *Kernel) migrationCutoverStore() (spi.MigrationCutoverStore, error) {
	store, ok := k.store.(spi.MigrationCutoverStore)
	if !ok {
		return nil, domain.InvalidState("migration cutover storage is unavailable")
	}
	return store, nil
}

func (k *Kernel) QueueMigrationCutoverPass(ctx context.Context, actor domain.Principal, id domain.MigrationJobID, opts spi.MigrationCutoverOptions) (domain.MigrationJob, error) {
	if err := auth.RequireAdmin(actor); err != nil {
		return domain.MigrationJob{}, err
	}
	if opts.Mode != "sync" && opts.Mode != "retry" {
		return domain.MigrationJob{}, domain.InvalidInput("unknown cutover operation")
	}
	if err := validateCutoverFilter(opts.Filter); err != nil {
		return domain.MigrationJob{}, err
	}
	job, err := k.store.GetMigrationJob(ctx, id)
	if err != nil {
		return job, err
	}
	source, err := k.store.GetMigrationSource(ctx, job.SourceID)
	if err != nil {
		return job, err
	}
	target, err := k.store.GetRepository(ctx, job.TargetRepoID)
	if err != nil {
		return job, err
	}
	return k.enqueueCutover(ctx, actor, source, target, job, opts)
}

func validateCutoverFilter(filter spi.MigrationItemFilter) error {
	if filter.Kind != "" && !filter.Kind.Valid() || filter.Status != "" && !filter.Status.Valid() && filter.Status != "attention" ||
		len(filter.Keys) > 200 || filter.Limit < 0 || filter.Limit > 200 || filter.Offset < 0 {
		return domain.InvalidInput("invalid migration item filter")
	}
	for _, key := range filter.Keys {
		if strings.TrimSpace(key) == "" || strings.ContainsRune(key, 0) || len(key) > 4096 {
			return domain.InvalidInput("invalid migration item identifier")
		}
	}
	return nil
}

func (k *Kernel) MigrationCutoverReport(ctx context.Context, actor domain.Principal, id domain.MigrationJobID, filter spi.MigrationItemFilter) (spi.MigrationCutoverState, error) {
	if err := auth.RequireAdmin(actor); err != nil {
		return spi.MigrationCutoverState{}, err
	}
	if err := validateCutoverFilter(filter); err != nil {
		return spi.MigrationCutoverState{}, err
	}
	store, err := k.migrationCutoverStore()
	if err != nil {
		return spi.MigrationCutoverState{}, err
	}
	if filter.Limit == 0 {
		filter.Limit = 50
	}
	return store.MigrationCutoverReport(ctx, id, filter)
}

func (k *Kernel) MigrationCutoverReadiness(ctx context.Context, actor domain.Principal, id domain.MigrationJobID, sourceWide bool, limit, offset int) ([]spi.MigrationCutoverState, error) {
	if err := auth.RequireAdmin(actor); err != nil {
		return nil, err
	}
	filter := spi.MigrationItemFilter{Status: "attention", Limit: limit, Offset: offset}
	if err := validateCutoverFilter(filter); err != nil {
		return nil, err
	}
	if filter.Limit == 0 {
		filter.Limit = 50
	}
	store, err := k.migrationCutoverStore()
	if err != nil {
		return nil, err
	}
	return store.MigrationCutoverReadiness(ctx, id, sourceWide, filter)
}

func (k *Kernel) enqueueCutover(ctx context.Context, actor domain.Principal, source domain.MigrationSource, target domain.Repository, job domain.MigrationJob, opts spi.MigrationCutoverOptions) (domain.MigrationJob, error) {
	store, err := k.migrationCutoverStore()
	if err != nil {
		return job, err
	}
	driver, ok := k.migrationDrivers.Get(source.Driver)
	if !ok {
		return job, domain.InvalidState("migration source driver unavailable")
	}
	if _, ok := driver.(spi.MigrationCutoverDriver); !ok {
		return job, domain.InvalidInput("source driver does not support cutover reconciliation")
	}
	if job.DryRun || job.SourceRepoName == "" {
		return job, domain.InvalidInput("cutover requires a source repository and a persistent migration")
	}
	var task *domain.AsyncJob
	if k.jobEnqueuer != nil {
		task = &domain.AsyncJob{Kind: domain.JobKindMigrationSync, CreatedBy: actor.Username, RepoID: &target.ID, MaxAttempts: 3}
	}
	job, err = store.QueueMigrationCutover(ctx, job, task, opts)
	if err != nil {
		return job, err
	}
	k.emit(ctx, actor, "migration_cutover."+opts.Mode, "migration_job", job.ID.String(), "queued", struct {
		SourceRepo string `json:"sourceRepo"`
		TargetRepo string `json:"targetRepo"`
	}{job.SourceRepoName, target.Name}, target)
	k.launchLocalMigration(actor, source, target, job)
	return job, nil
}

func (k *Kernel) runCutover(ctx context.Context, actor domain.Principal, src domain.MigrationSource, target domain.Repository, job domain.MigrationJob, store spi.MigrationCutoverStore, state spi.MigrationCutoverState) (runErr error) {
	if state.Mode == "" {
		return nil
	}
	now := time.Now().UTC()
	state.Job = job
	state.Job.Status, state.Job.StartedAt = domain.MigrationStatusRunning, &now
	if err := k.store.UpdateMigrationJob(ctx, state.Job); err != nil {
		return err
	}
	var evidence *string
	defer func() {
		// A canceled worker may still have committed an item. Leave a durable
		// blocked status and require a new pass before allowing cutover.
		saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if runErr != nil {
			state.Job.Status, state.Job.LastError = domain.MigrationStatusFailed, cutoverReason(runErr)
			evidence = nil
			if state.Mode == "sync" {
				state.GovernanceEvidence = nil
			}
		} else {
			state.Job.Status = domain.MigrationStatusCompleted
		}
		if err := store.FinishMigrationCutover(saveCtx, state, state.Mode == "sync" && evidence != nil, evidence); err != nil {
			runErr = err
		}
	}()
	driver, ok := k.migrationDrivers.Get(src.Driver)
	if !ok {
		return domain.InvalidState("migration source driver unavailable")
	}
	format, ok := k.formats.Get(target.Format)
	if !ok {
		return domain.UnsupportedFormat(target.Format)
	}

	if state.Mode == "sync" {
		cutoverDriver, ok := driver.(spi.MigrationCutoverDriver)
		if !ok {
			return domain.InvalidState("migration cutover driver unavailable")
		}
		plan, err := cutoverDriver.PlanCutover(ctx, src, job.SourceRepoName, target)
		if err != nil {
			return err
		}
		if err := store.ApplyMigrationGovernance(ctx, state, plan); err != nil {
			return err
		}
		state.WritePolicy = plan.WritePolicy
		if !plan.RepositoryValid {
			state.GovernanceEvidence = nil
			return nil
		}
		governance, err := store.MigrationTargetEvidence(ctx, target.ID, false)
		if err != nil {
			return err
		}
		state.GovernanceEvidence = &governance
	} else {
		governance, err := store.MigrationTargetEvidence(ctx, target.ID, false)
		if err != nil {
			return err
		}
		if state.GovernanceEvidence == nil || *state.GovernanceEvidence != governance {
			return domain.Conflict("target governance changed since the last inventory pass; synchronize before retrying")
		}
	}

	if target.Type == domain.RepoTypeHosted {
		if err := k.reconcileCutoverAssets(ctx, actor, src, target, driver, format, store, &state); err != nil {
			if blocker, ok := errors.AsType[MigrationParityBlocker](err); ok && blocker.Code == parityInventoryIncomplete {
				item := cutoverInventoryItem(spi.MigrationBlocked, migrationParityReason(blocker))
				return store.RecordMigrationItems(ctx, state, []spi.MigrationItem{item}, false)
			}
			return err
		}
	}
	report, err := store.MigrationCutoverReport(ctx, job.ID, spi.MigrationItemFilter{Limit: 1})
	if err != nil {
		return err
	}
	if cutoverHasUnresolvedFailure(report.Counts) {
		return store.RecordMigrationItems(ctx, state, []spi.MigrationItem{cutoverInventoryItem(spi.MigrationBlocked, "source items still require reconciliation")}, false)
	}
	if target.Type == domain.RepoTypeHosted {
		if _, ok := format.(spi.RepositoryReindexer); ok {
			if _, err := k.reindexRepository(spi.WithMigrationReindex(ctx), actor, target, format); err != nil {
				return err
			}
		}
	}
	governance, err := store.MigrationTargetEvidence(ctx, target.ID, false)
	if err != nil {
		return err
	}
	if state.GovernanceEvidence == nil || governance != *state.GovernanceEvidence {
		return domain.Conflict("target governance changed during the migration pass")
	}
	before, err := store.MigrationTargetEvidence(ctx, target.ID, true)
	if err != nil {
		return err
	}
	// Verify the entire inventory after retry, including live reads wherever
	// source digests were unavailable.
	strict := false
	verified, err := k.VerifyMigrationParity(ctx, actor, src.ID, VerifyMigrationInput{
		SourceRepoName: job.SourceRepoName, TargetRepoID: target.ID, AllowExtraInArka: &strict,
	})
	if err != nil {
		return err
	}
	item := cutoverInventoryItem(spi.MigrationSucceeded, "")
	if !verified.ReadyForCutover {
		item = cutoverInventoryItem(spi.MigrationBlocked, migrationParityReason(verified.Blockers...))
	}
	after, err := store.MigrationTargetEvidence(ctx, target.ID, true)
	if err != nil {
		return err
	}
	if item.Status == spi.MigrationSucceeded && before != after {
		item = cutoverInventoryItem(spi.MigrationBlocked, "target changed during verification; synchronize again")
	}
	if item.Status == spi.MigrationSucceeded {
		if target.Type == domain.RepoTypeHosted {
			after, err = store.ApplyMigrationWritePolicy(ctx, state, state.WritePolicy, after)
			if err != nil {
				return err
			}
		}
		evidence = &after
	}
	return store.RecordMigrationItems(ctx, state, []spi.MigrationItem{item}, false)
}

func cutoverInventoryItem(status spi.MigrationItemStatus, reason string) spi.MigrationItem {
	return spi.MigrationItem{Kind: spi.MigrationRepository, Key: "inventory", Status: status, Reason: reason}
}

func cutoverHasUnresolvedFailure(counts []spi.MigrationItemCount) bool {
	for _, count := range counts {
		if count.Count > 0 && (count.Status == spi.MigrationFailed ||
			(count.Kind == spi.MigrationAsset && (count.Status == spi.MigrationBlocked || count.Status == spi.MigrationManual))) {
			return true
		}
	}
	return false
}

func cutoverReason(err error) string {
	var requestErr *url.Error
	if errors.As(err, &requestErr) {
		// Upstream redirects and download links can carry credentials in the URL.
		err = fmt.Errorf("upstream HTTP request failed: %w", requestErr.Err)
	}
	return strings.ToValidUTF8(strings.ReplaceAll(err.Error(), "\x00", "�"), "�")
}
