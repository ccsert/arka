package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/jackc/pgx/v5"
)

func (s *Store) JobSummary(ctx context.Context) (domain.AsyncJobSummary, error) {
	var out domain.AsyncJobSummary
	err := s.pool.QueryRow(ctx, `
  SELECT COUNT(*) FILTER(WHERE status='running'), COUNT(*) FILTER(WHERE status='queued'),
         COUNT(*) FILTER(WHERE status='succeeded'),
         COUNT(*) FILTER(WHERE acknowledged_at IS NULL AND status IN ('failed','dead_letter')),
         COUNT(*) FILTER(WHERE acknowledged_at IS NOT NULL AND status IN ('failed','dead_letter'))
  FROM async_jobs
 `).Scan(&out.Running, &out.Queued, &out.Succeeded, &out.OpenFailures, &out.AcknowledgedFailures)
	if err != nil {
		return out, domain.Internal("summarize jobs", err)
	}
	return out, nil
}

func (s *Store) SetJobAcknowledgement(ctx context.Context, id domain.AsyncJobID, actor, reason string, acknowledged bool, expectedUpdatedAt time.Time) (domain.AsyncJob, error) {
	j, err := scanJob(s.pool.QueryRow(ctx, `
  UPDATE async_jobs SET acknowledged_at=CASE WHEN $2 THEN clock_timestamp() ELSE NULL END,
         acknowledged_by=CASE WHEN $2 THEN $3 ELSE '' END,
         acknowledgement_reason=CASE WHEN $2 THEN $4 ELSE '' END,
         updated_at=clock_timestamp()
  WHERE id=$1 AND status IN ('failed','dead_letter') AND updated_at=$5
    AND (acknowledged_at IS NOT NULL) <> $2
  RETURNING `+jobColumns, id, acknowledged, actor, reason, expectedUpdatedAt))
	if errors.Is(err, pgx.ErrNoRows) {
		if _, err = s.GetAsyncJob(ctx, id); err != nil {
			return j, err
		}
		return j, domain.Conflict("job or acknowledgement changed; refresh before trying again")
	}
	if err != nil {
		return j, domain.Internal("set job acknowledgement", err)
	}
	return j, nil
}
