package postgres

import (
	"context"
	"errors"
	"github.com/ccsert/arka/internal/domain"
	"github.com/jackc/pgx/v5"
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
	return scanUpload(s.pool.QueryRow(ctx, "INSERT INTO upload_sessions(id,repo_id,pool_id,target_key,staging_prefix) SELECT $1,id,pool_id,$3,$4 FROM repositories WHERE id=$2 AND repo_type='hosted' AND write_policy<>'deny' RETURNING "+uploadColumns, id, r.ID, target, "staging/"+id.String()+"/"))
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
		tag, err := tx.Exec(ctx, "UPDATE upload_sessions SET offset_bytes=$2,parts_json=$3,sha256_state=$4,digest=$5,cancelled=$6,updated_at=now(),expires_at=now()+interval '24 hours' WHERE id=$1 AND offset_bytes=$7", id, u.Offset, u.Parts, u.HashState, u.Digest, u.Cancelled, oldOffset)
		if err == nil && tag.RowsAffected() != 1 {
			return domain.Conflict("upload offset changed")
		}
		return err
	}
	if p, ok := ctx.Value(publicationKey{}).(publication); ok && p.store == s {
		return apply(p.tx)
	}
	return pgx.BeginFunc(ctx, s.pool, apply)
}

func (s *Store) PendingUploadCleanup(ctx context.Context) ([]domain.UploadID, error) {
	rows, err := s.pool.Query(ctx, "SELECT id FROM upload_sessions WHERE expires_at<=now() OR (NOT cleaned AND (cancelled OR digest<>'')) ORDER BY expires_at LIMIT 100")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[domain.UploadID])
}
func (s *Store) CleanUpload(ctx context.Context, id domain.UploadID, clear func(domain.UploadSession) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		u, err := scanUpload(tx.QueryRow(ctx, "SELECT "+uploadColumns+" FROM upload_sessions WHERE id=$1 AND (expires_at<=now() OR (NOT cleaned AND (cancelled OR digest<>''))) FOR UPDATE", id))
		if domain.IsCode(err, domain.ErrCodeNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if !u.Cleaned {
			if err = clear(u); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, "UPDATE upload_sessions SET cleaned=true,parts_json='[]',sha256_state=NULL WHERE id=$1", id)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "DELETE FROM upload_sessions WHERE id=$1 AND expires_at<=now()", id)
		return err
	})
}
