package postgres

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// LISTEN needs one persistent session per worker instance. Keep it outside the
// query pool so advisory locks, callbacks and lease heartbeats retain their slots.
func (s *Store) ListenForJobs(ctx context.Context, wake func()) error {
	conn, err := pgx.ConnectConfig(ctx, s.pool.Config().ConnConfig.Copy())
	if err != nil {
		return err
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = conn.Close(closeCtx)
	}()
	if _, err := conn.Exec(ctx, "LISTEN arka_jobs"); err != nil {
		return err
	}
	wake() // Drain after LISTEN is committed, including jobs queued during reconnection.
	for {
		if _, err := conn.WaitForNotification(ctx); err != nil {
			return err
		}
		wake()
	}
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
