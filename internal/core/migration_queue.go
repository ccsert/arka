package core

import (
	"context"
	"encoding/json"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (k *Kernel) queueMigrationJob(ctx context.Context, actor domain.Principal, job domain.MigrationJob, resume bool) (domain.MigrationJob, error) {
	task := domain.AsyncJob{Kind: domain.JobKindMigrationSync, CreatedBy: actor.Username, RepoID: &job.TargetRepoID}
	task.Payload, _ = json.Marshal(spi.MigrationJobPayload{MigrationJobID: job.ID})
	if queue, ok := k.jobEnqueuer.(spi.MigrationJobQueue); ok {
		return queue.QueueMigrationJob(ctx, job, task, resume)
	}
	var err error
	if resume {
		err = k.store.UpdateMigrationJob(ctx, job)
	} else {
		job, err = k.store.CreateMigrationJob(ctx, job)
	}
	if err == nil && k.jobEnqueuer != nil {
		_, err = k.jobEnqueuer.EnqueueAsyncJob(ctx, task)
	}
	return job, err
}

func (k *Kernel) launchLocalMigration(actor domain.Principal, src domain.MigrationSource, target domain.Repository, job domain.MigrationJob) {
	if k.jobEnqueuer != nil {
		return
	}
	k.bgMu.Lock()
	defer k.bgMu.Unlock()
	if k.bgCtx.Err() != nil {
		return
	}
	k.bgWG.Go(func() {
		handled, err := k.dispatchMigrationCutover(k.bgCtx, actor, src, target, job)
		if !handled && err == nil {
			k.runMigrationJob(k.bgCtx, actor, src, target, job)
		}
	})
}

func (k *Kernel) dispatchMigrationCutover(ctx context.Context, actor domain.Principal, src domain.MigrationSource, target domain.Repository, job domain.MigrationJob) (bool, error) {
	store, ok := k.store.(spi.MigrationCutoverStore)
	if !ok {
		return false, nil
	}
	state, err := store.MigrationCutover(ctx, job.ID)
	if domain.IsCode(err, domain.ErrCodeNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if k.jobEnqueuer != nil && spi.CutoverRevision(ctx) != state.Revision {
		// A previously completed or superseded queue entry may be redelivered.
		return true, nil
	}
	return true, k.runCutover(ctx, actor, src, target, job, store, state)
}

func (k *Kernel) ExecuteMigrationJobByID(ctx context.Context, id domain.MigrationJobID, actorUsername string) error {
	job, err := k.store.GetMigrationJob(ctx, id)
	if err != nil {
		return err
	}
	if job.Status == domain.MigrationStatusCompleted {
		return nil
	}
	src, err := k.store.GetMigrationSource(ctx, job.SourceID)
	if err != nil {
		return err
	}
	target, err := k.store.GetRepository(ctx, job.TargetRepoID)
	if err != nil {
		return err
	}
	// Only a previously authorized migration queue entry can reach the worker.
	actor := domain.Principal{Username: actorUsername, Authenticated: true, Role: domain.RoleAdmin}
	if handled, err := k.dispatchMigrationCutover(ctx, actor, src, target, job); handled || err != nil {
		return err
	}
	if target.Type != domain.RepoTypeHosted {
		return domain.InvalidState("migration target is no longer hosted")
	}
	if job.Status == domain.MigrationStatusFailed {
		// A failed pass may have checkpointed past individual download failures.
		driver, _ := k.migrationDrivers.Get(src.Driver)
		_, since := splitMigrationCheckpoint(driver, job.ContinuationToken)
		job.ContinuationToken = migrationCheckpoint("", since)
		job.FailedCount = 0
		job.LastError = ""
	}
	k.runMigrationJob(ctx, domain.Principal{Username: actorUsername}, src, target, job)
	job, err = k.store.GetMigrationJob(ctx, id)
	if err != nil {
		return err
	}
	if job.Status != domain.MigrationStatusCompleted {
		return domain.InvalidState("migration did not complete: " + job.LastError)
	}
	return nil
}
