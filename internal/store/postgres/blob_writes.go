package postgres

import (
	"context"
	"errors"

	"github.com/ccsert/arka/internal/domain"
	"github.com/jackc/pgx/v5"
)

const blobColumns = "id, pool_id, sha256, sha1, md5, size_bytes, created_at, sha512, COALESCE(storage_key, '')"

func scanBlob(row pgx.Row) (b domain.Blob, err error) {
	err = row.Scan(&b.ID, &b.PoolID, &b.SHA256, &b.SHA1, &b.MD5, &b.SizeBytes, &b.CreatedAt, &b.SHA512, &b.StorageKey)
	return b, err
}

func insertBlob(ctx context.Context, tx pgx.Tx, blob domain.Blob) (domain.Blob, error) {
	return scanBlob(tx.QueryRow(ctx, `
  INSERT INTO blobs (id, pool_id, sha256, sha1, md5, size_bytes, sha512, storage_key)
  VALUES ($1, $2, $3, $4, $5, $6, $7, NULLIF($8, ''))
  ON CONFLICT (pool_id, sha256) DO UPDATE SET sha512 = COALESCE(NULLIF(blobs.sha512, ''), EXCLUDED.sha512)
  RETURNING `+blobColumns, blob.ID, blob.PoolID, blob.SHA256, blob.SHA1, blob.MD5, blob.SizeBytes, blob.SHA512, blob.StorageKey))
}

func (s *Store) PrepareBlobWrite(ctx context.Context, candidate domain.Blob) (domain.Blob, error) {
	var blob domain.Blob
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if err := lockBlob(ctx, tx, candidate); err != nil {
			return err
		}
		var err error
		blob, err = scanBlob(tx.QueryRow(ctx, "SELECT "+blobColumns+" FROM blobs WHERE pool_id=$1 AND sha256=$2", candidate.PoolID, candidate.SHA256))
		if err == nil && blob.SHA512 == "" && candidate.SHA512 != "" {
			blob.SHA512 = candidate.SHA512
			_, err = tx.Exec(ctx, "UPDATE blobs SET sha512=$2 WHERE id=$1", blob.ID, blob.SHA512)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		blob = candidate
		_, err = tx.Exec(ctx, `
   INSERT INTO pending_blob_deletes(id,pool_id,sha256,size_bytes,created_at,storage_key,write_unconfirmed,retry_after)
   VALUES ($1,$2,$3,$4,now(),$5,TRUE,now()+interval '1 minute')`,
			blob.ID, blob.PoolID, blob.SHA256, blob.SizeBytes, blob.StorageKey)
		return err
	})
	if err != nil {
		return domain.Blob{}, domain.Internal("prepare blob write", err)
	}
	return blob, nil
}

func (s *Store) CommitBlobWrite(ctx context.Context, candidate domain.Blob) (domain.Blob, error) {
	var blob domain.Blob
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if err := lockBlob(ctx, tx, candidate); err != nil {
			return err
		}
		var id domain.BlobID
		err := tx.QueryRow(ctx, `SELECT id FROM pending_blob_deletes
   WHERE id=$1 AND storage_key=$2 AND NOT gc_claimed FOR UPDATE`, candidate.ID, candidate.StorageKey).Scan(&id)
		if err != nil {
			return err
		}
		blob, err = insertBlob(ctx, tx, candidate)
		if err != nil {
			return err
		}
		if blob.ID == candidate.ID {
			_, err = tx.Exec(ctx, "DELETE FROM pending_blob_deletes WHERE id=$1", id)
		} else {
			_, err = tx.Exec(ctx, confirmBlobWriteSQL, id)
		}
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Blob{}, domain.Conflict("blob write was reclaimed, retry the upload")
	}
	if err != nil {
		return domain.Blob{}, domain.Internal("commit blob write", err)
	}
	return blob, nil
}

const confirmBlobWriteSQL = `UPDATE pending_blob_deletes
 SET write_unconfirmed=FALSE, retry_after=now() WHERE id=$1`

func (s *Store) ConfirmUnpublishedBlobWrite(ctx context.Context, id domain.BlobID) error {
	_, err := s.pool.Exec(ctx, confirmBlobWriteSQL, id)
	return err
}

func (s *Store) LookupBlobObjectKey(ctx context.Context, pool domain.PoolID, digest string) (string, error) {
	var key string
	err := s.pool.QueryRow(ctx, "SELECT COALESCE(storage_key,sha256) FROM blobs WHERE pool_id=$1 AND sha256=$2", pool, digest).Scan(&key)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", domain.NotFound("blob not found")
	}
	if err != nil {
		return "", domain.Internal("lookup blob object key", err)
	}
	return key, nil
}
