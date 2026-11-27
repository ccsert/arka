package postgres

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
)

func (s *Store) AsyncJobQueueDepth(ctx context.Context) (queued, running int64, err error) {
	err = s.pool.QueryRow(ctx, `
		SELECT COUNT(*) FILTER (WHERE status = 'queued'), COUNT(*) FILTER (WHERE status = 'running')
		FROM async_jobs WHERE status IN ('queued', 'running')
	`).Scan(&queued, &running)
	if err != nil {
		err = domain.Internal("measure asynchronous job queue", err)
	}
	return
}
