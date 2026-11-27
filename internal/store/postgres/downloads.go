package postgres

import (
	"context"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

type downloadWrite struct {
	ctx context.Context
	err error
}

func (s *Store) RecordAssetDownload(ctx context.Context, id domain.AssetID) error {
	write := &downloadWrite{ctx: ctx}
	s.downloads.run(id, write, func(batch []*downloadWrite) {
		var live []*downloadWrite
		for _, w := range batch {
			if w.err = w.ctx.Err(); w.err == nil {
				live = append(live, w)
			}
		}
		if len(live) == 0 {
			return
		}
		ctx := live[0].ctx
		if len(live) > 1 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
		}
		_, err := s.pool.Exec(ctx, `UPDATE assets SET download_count=download_count+$2,
			last_downloaded_at=greatest(last_downloaded_at,clock_timestamp()) WHERE id=$1`, id, len(live))
		if err != nil {
			for _, w := range live {
				w.err = domain.Internal("record asset download", err)
			}
		}
	})
	return write.err
}
