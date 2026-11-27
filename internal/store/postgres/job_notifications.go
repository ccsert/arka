package postgres

import (
	"context"
	"time"
)

func (s *Store) ListenForJobs(ctx context.Context, wake func()) error {
	return s.listen(ctx, "arka_jobs", wake)
}

func (s *Store) NextJobDelay(ctx context.Context, fallback time.Duration) (time.Duration, error) {
	var seconds *float64
	err := s.pool.QueryRow(ctx, `SELECT extract(epoch FROM least(
		(SELECT min(run_after) FROM async_jobs WHERE status='queued'),
		(SELECT min(lease_until) FROM async_jobs WHERE status='running' AND lease_until IS NOT NULL)
	)-now())::float8`).Scan(&seconds)
	if err != nil || seconds == nil {
		return fallback, err
	}
	if *seconds >= fallback.Seconds() {
		return fallback, nil
	}
	return max(time.Millisecond*25, time.Duration(*seconds*float64(time.Second))), nil
}
