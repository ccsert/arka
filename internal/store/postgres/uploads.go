package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/jackc/pgx/v5"
)

// Allow a storage request that outlived its client to settle before we
// permanently close cleanup. A terminal session can still be cleaned eagerly.
const (
	uploadCleanupQuietMinutes = 5
	uploadCleanupDBTimeout    = 3 * time.Second
)

const uploadColumns = "id,repo_id,pool_id,target_key,offset_bytes,parts_json,sha256_state,digest,cancelled,cleaned,expires_at"

func scanUpload(row pgx.Row) (u domain.UploadSession, err error) {
	err = row.Scan(&u.ID, &u.RepoID, &u.PoolID, &u.Target, &u.Offset, &u.Parts, &u.HashState, &u.Digest, &u.Cancelled, &u.Cleaned, &u.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		err = domain.NotFound("upload session not found")
	}
	return
}

func (s *Store) CreateUpload(ctx context.Context, r domain.Repository, target string) (domain.UploadSession, error) {
	id := domain.NewUploadID()
	var session domain.UploadSession
	err := s.withRepositoryWrite(ctx, r.ID, func(tx pgx.Tx, usage lockedRepositoryUsage) error {
		if usage.repoType != domain.RepoTypeHosted {
			return domain.InvalidState("uploads require a hosted repository")
		}
		if usage.policy == domain.WriteDeny {
			return domain.WritesDenied()
		}
		var err error
		session, err = scanUpload(tx.QueryRow(ctx, "INSERT INTO upload_sessions(id,repo_id,pool_id,target_key,staging_prefix) SELECT $1,id,pool_id,$3,$4 FROM repositories WHERE id=$2 RETURNING "+uploadColumns, id, r.ID, target, "staging/"+id.String()+"/"))
		return err
	})
	return session, err
}
func (s *Store) ReadUpload(ctx context.Context, id domain.UploadID) (domain.UploadSession, error) {
	return scanUpload(s.pool.QueryRow(ctx, "SELECT "+uploadColumns+" FROM upload_sessions WHERE id=$1 AND expires_at>now()", id))
}

// MutateUpload holds the row lock across staging I/O. A failed transaction can
// leave only unreferenced trailing part keys, reclaimed by prefix cleanup.
func (s *Store) MutateUpload(ctx context.Context, id domain.UploadID, fn func(*domain.UploadSession) error) error {
	apply := func(tx pgx.Tx) error {
		u, err := scanUpload(tx.QueryRow(ctx, "SELECT "+uploadColumns+" FROM upload_sessions WHERE id=$1 AND expires_at>clock_timestamp() FOR UPDATE", id))
		if err != nil {
			return err
		}
		oldOffset := u.Offset
		if err = fn(&u); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, "UPDATE upload_sessions SET offset_bytes=$2,parts_json=$3,sha256_state=$4,digest=$5,cancelled=$6,updated_at=clock_timestamp(),expires_at=clock_timestamp()+interval '24 hours' WHERE id=$1 AND offset_bytes=$7 AND expires_at>clock_timestamp() AND EXISTS (SELECT 1 FROM repositories WHERE id=upload_sessions.repo_id AND repo_type='hosted' AND write_policy<>'deny')", id, u.Offset, u.Parts, u.HashState, u.Digest, u.Cancelled, oldOffset)
		if err == nil && tag.RowsAffected() != 1 {
			// The row lock holds the offset stable. A policy change or expiration
			// can still invalidate the write while its callback was running.
			var now time.Time
			if err := tx.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&now); err != nil {
				return err
			}
			if !u.ExpiresAt.After(now) {
				return domain.NotFound("upload session not found")
			}
			return domain.WritesDenied()
		}
		return err
	}
	if p, ok := ctx.Value(publicationKey{}).(publication); ok && p.store == s {
		return apply(p.tx)
	}
	return pgx.BeginFunc(ctx, s.pool, apply)
}

func (s *Store) PendingUploadCleanup(ctx context.Context) ([]domain.UploadSession, error) {
	rows, err := s.pool.Query(ctx, `SELECT id,pool_id,cleaned FROM upload_sessions WHERE (expires_at<=now() AND (updated_at<expires_at OR updated_at<=now()-make_interval(mins=>$1)))
		OR (expires_at>now() AND NOT cleaned AND (cancelled OR digest<>'') AND updated_at<=now()-make_interval(mins=>$1))
		ORDER BY updated_at, id LIMIT 100`, uploadCleanupQuietMinutes)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (u domain.UploadSession, err error) {
		err = row.Scan(&u.ID, &u.PoolID, &u.Cleaned)
		return
	})
}
func (s *Store) CleanUpload(ctx context.Context, id domain.UploadID, clear func(domain.UploadSession) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), uploadCleanupDBTimeout)
		defer cancel()
		_ = tx.Rollback(cleanup)
	}()

	u, err := scanUpload(tx.QueryRow(ctx, `SELECT `+uploadColumns+` FROM upload_sessions WHERE id=$1
		AND (expires_at<=now() OR (NOT cleaned AND (cancelled OR digest<>'')))
		FOR UPDATE`, id))
	if domain.IsCode(err, domain.ErrCodeNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	// Even an already-cleaned expired session gets a final sweep. An eager
	// cleanup might have missed a PUT that was still committing remotely.
	if clearErr := clear(u); clearErr != nil {
		// Keep the lock and record the failed attempt even if storage I/O used
		// up the caller's deadline. This leaves the session eligible after the
		// quiet period, behind sessions that have waited longer.
		retry, cancel := context.WithTimeout(context.WithoutCancel(ctx), uploadCleanupDBTimeout)
		defer cancel()
		if _, err = tx.Exec(retry, "UPDATE upload_sessions SET updated_at=clock_timestamp() WHERE id=$1", id); err != nil {
			return errors.Join(clearErr, err)
		}
		return errors.Join(clearErr, tx.Commit(retry))
	}

	// A write that acquired the row before expiry may have held it long
	// past expires_at. Start the expiry quiet period under the lock,
	// after the first sweep and after every earlier writer has left.
	tag, err := tx.Exec(ctx, `UPDATE upload_sessions SET updated_at=clock_timestamp()
		WHERE id=$1 AND expires_at<=now() AND updated_at<expires_at`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 0 {
		return tx.Commit(ctx)
	}
	// Use the transaction start time so a sweep started inside the
	// quiet period cannot become final while its storage I/O is in flight.
	_, err = tx.Exec(ctx, `UPDATE upload_sessions SET cleaned=true,parts_json='[]',sha256_state=NULL
		WHERE id=$1 AND updated_at<=now()-make_interval(mins=>$2)`, id, uploadCleanupQuietMinutes)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, "DELETE FROM upload_sessions WHERE id=$1 AND expires_at<=now() AND updated_at<=now()-make_interval(mins=>$2)", id, uploadCleanupQuietMinutes)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
