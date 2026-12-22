package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/jackc/pgx/v5"
)

var _ spi.RetentionOperations = (*Store)(nil)

func decodeSchedule(raw []byte, s **domain.RetentionSchedule) error {
	if err := json.Unmarshal(raw, s); err != nil || *s == nil {
		return domain.InvalidState("invalid stored retention schedule")
	}
	_, err := (*s).Location()
	return err
}

// Changing the schedule revokes both outstanding previews and queued jobs.
// Keep the last claim day even across pause, rebind and re-enable.
func (s *Store) SetRetentionSchedule(ctx context.Context, c domain.RetentionScheduleChange) error {
	if c.ActorID.IsZero() {
		return domain.Forbidden("identified administrator required")
	}
	var raw []byte
	if c.Schedule != nil {
		if _, err := c.Schedule.Location(); err != nil {
			return err
		}
		var err error
		raw, err = json.Marshal(c.Schedule)
		if err != nil {
			return domain.Internal("encode schedule", err)
		}
	}
	tag, err := s.pool.Exec(ctx, `UPDATE retention_policies p SET shared_schedule=$3,shared_job=NULL,
 updated_at=GREATEST(clock_timestamp(),updated_at+interval '1 microsecond')
 WHERE repo_id=$1 AND library_managed AND updated_at=$2
 AND ($3::jsonb IS NULL OR (
 EXISTS(SELECT 1 FROM retention_bindings b JOIN retention_definitions d ON b.definition_id=d.id
        WHERE b.repo_id=p.repo_id AND NOT d.protect_only)
 AND EXISTS(SELECT 1 FROM retention_run_plans r
  WHERE r.id=$4 AND r.actor_id=$5 AND r.repo_id=p.repo_id AND r.policy_id=p.id
  AND r.revision=(SELECT retention_revision FROM repositories WHERE id=p.repo_id AND online) AND r.policy_updated_at=p.updated_at AND r.result IS NULL AND r.expires_at>clock_timestamp())))`,
		c.RepoID, c.Expected, raw, c.PlanID, c.ActorID)
	if err != nil {
		return domain.Internal("save retention schedule", err)
	}
	if tag.RowsAffected() != 1 {
		return domain.Conflict("shared cleanup policy or preview unavailable; reload and preview again")
	}
	return nil
}

// Read only opted-in schedules. The row claim and queue write commit together.
// A missing hour is skipped and a repeated hour gets the same local day key.
func (s *Store) EnqueueDailyRetention(ctx context.Context) error {
	rows, err := s.pool.Query(ctx, `SELECT p.repo_id,p.updated_at,p.shared_schedule,p.shared_day,statement_timestamp()
 FROM retention_policies p JOIN repositories r ON p.repo_id=r.id
 WHERE p.library_managed AND p.shared_schedule IS NOT NULL AND r.online`)
	if err != nil {
		return domain.Internal("list scheduled retention", err)
	}
	type entry struct {
		id           domain.RepoID
		version, now time.Time
		raw          []byte
		day          *string
	}
	entries, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (entry, error) {
		var e entry
		err := row.Scan(&e.id, &e.version, &e.raw, &e.day, &e.now)
		return e, err
	})
	if err != nil {
		return domain.Internal("read scheduled retention", err)
	}
	var failures error
	for _, e := range entries {
		var schedule *domain.RetentionSchedule
		if err := decodeSchedule(e.raw, &schedule); err != nil {
			failures = errors.Join(failures, err)
			continue
		}
		loc, _ := schedule.Location()
		now := e.now.In(loc)
		day := now.Format(time.DateOnly)
		if now.Hour() != schedule.Hour || e.day != nil && *e.day >= day {
			continue
		}
		err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			job := domain.AsyncJob{ID: domain.NewAsyncJobID(), RepoID: &e.id, Kind: domain.JobKindRetentionRun, MaxAttempts: 1}
			tag, err := tx.Exec(ctx, `UPDATE retention_policies SET shared_day=$3,shared_job=$4
 WHERE repo_id=$1 AND updated_at=$2 AND library_managed AND shared_schedule IS NOT NULL
 AND (shared_day IS NULL OR shared_day<$3)`, e.id, e.version, day, job.ID)
			if err != nil {
				return domain.Internal("claim scheduled retention", err)
			}
			if tag.RowsAffected() == 0 {
				return nil
			}
			job.Payload, err = json.Marshal(spi.MaintenanceJobPayload{ScheduledPolicyVersion: &e.version})
			if err != nil {
				return domain.Internal("encode daily retention job", err)
			}
			_, err = enqueueAsyncJob(ctx, tx, job)
			return err
		})
		failures = errors.Join(failures, err)
	}
	return failures
}
