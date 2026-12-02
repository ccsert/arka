package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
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

func (s *Store) PrepareBlobWrite(ctx context.Context, candidate domain.Blob, missing *domain.Blob) (domain.Blob, error) {
	return s.prepareBlobWrite(ctx, candidate, missing, spi.BlobWriteLease)
}

func (s *Store) prepareBlobWrite(ctx context.Context, candidate domain.Blob, missing *domain.Blob, lease time.Duration) (domain.Blob, error) {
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
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err == nil && (missing == nil || blob.ID != missing.ID || blob.StorageKey != missing.StorageKey) {
			return nil
		}
		blob = candidate
		_, err = tx.Exec(ctx, `
            WITH issued AS MATERIALIZED (SELECT clock_timestamp() AS at)
            INSERT INTO pending_blob_deletes
                (id,pool_id,sha256,size_bytes,created_at,storage_key,write_unconfirmed,lease_expires_at,retry_after)
            SELECT $1,$2,$3,$4,at,$5,TRUE,at+$6*interval '1 second',at+($6+$7)*interval '1 second'
            FROM issued`,
			blob.ID, blob.PoolID, blob.SHA256, blob.SizeBytes, blob.StorageKey,
			lease.Seconds(), spi.BlobWriteCleanupGrace.Seconds())
		return err
	})
	if err != nil {
		return domain.Blob{}, domain.Internal("prepare blob write", err)
	}
	return blob, nil
}

func (s *Store) RenewBlobWriteLease(ctx context.Context, id domain.BlobID) error {
	tag, err := s.pool.Exec(ctx, `
  UPDATE pending_blob_deletes
  SET lease_expires_at=LEAST(now()+$2*interval '1 second',created_at+$3*interval '1 second'),
      retry_after=LEAST(now()+$2*interval '1 second',created_at+$3*interval '1 second')+$4*interval '1 second'
  WHERE id=$1 AND write_unconfirmed AND NOT gc_claimed
      AND lease_expires_at>clock_timestamp() AND created_at+$3*interval '1 second'>clock_timestamp()`,
		id, spi.BlobWriteLease.Seconds(), spi.BlobWriteMaxDuration.Seconds(), spi.BlobWriteCleanupGrace.Seconds())
	if err != nil {
		return domain.Internal("renew blob write lease", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.Conflict("blob write lease expired, retry the upload")
	}
	return nil
}

func (s *Store) CommitBlobWrite(ctx context.Context, candidate domain.Blob, missing *domain.Blob) (domain.Blob, error) {
	return commitBlobWrite(ctx, candidate, missing, func(commit func(pgx.Tx) error) error {
		return pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, commit)
	})
}

func (s *Store) CommitBlobWriteInPublication(ctx context.Context, candidate domain.Blob, missing *domain.Blob) (domain.Blob, error) {
	p, ok := ctx.Value(publicationKey{}).(publication)
	if !ok || p.store != s {
		return domain.Blob{}, domain.InvalidState("blob registration requires a catalog transaction")
	}
	return commitBlobWrite(ctx, candidate, missing, func(commit func(pgx.Tx) error) error {
		return commit(p.tx)
	})
}

func commitBlobWrite(ctx context.Context, candidate domain.Blob, missing *domain.Blob, transact func(func(pgx.Tx) error) error) (domain.Blob, error) {
	var blob domain.Blob
	err := transact(func(tx pgx.Tx) error {
		if err := lockBlob(ctx, tx, candidate); err != nil {
			return err
		}
		var id domain.BlobID
		err := tx.QueryRow(ctx, `SELECT id FROM pending_blob_deletes
   WHERE id=$1 AND storage_key=$2 AND NOT gc_claimed AND lease_expires_at>clock_timestamp() FOR UPDATE`, candidate.ID, candidate.StorageKey).Scan(&id)
		if err != nil {
			return err
		}
		if missing != nil {
			blob, err = repairBlob(ctx, tx, candidate, *missing)
			if err == nil {
				_, err = tx.Exec(ctx, "DELETE FROM pending_blob_deletes WHERE id=$1", id)
				return err
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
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

// Under the digest lock, replace only the observed stale address. Assets retain
// their existing BlobID. The retired address is reclaimed under a distinct ID.
func repairBlob(ctx context.Context, tx pgx.Tx, candidate, missing domain.Blob) (domain.Blob, error) {
	blob, err := scanBlob(tx.QueryRow(ctx, `
  UPDATE blobs SET storage_key=$4,sha512=COALESCE(NULLIF(sha512,''),$5)
  WHERE id=$1 AND pool_id=$6 AND sha256=$2 AND COALESCE(storage_key,'')=$3
  RETURNING `+blobColumns, missing.ID, candidate.SHA256, missing.StorageKey, candidate.StorageKey, candidate.SHA512, candidate.PoolID))
	if err != nil {
		return domain.Blob{}, err
	}
	_, err = tx.Exec(ctx, `
  INSERT INTO pending_blob_deletes(id,pool_id,sha256,storage_key,size_bytes,created_at)
  VALUES ($1,$2,$3,NULLIF($4,''),$5,now())`,
		domain.NewBlobID(), blob.PoolID, blob.SHA256, missing.StorageKey, blob.SizeBytes)
	return blob, err
}

const confirmBlobWriteSQL = `UPDATE pending_blob_deletes
 SET write_unconfirmed=FALSE, lease_expires_at=NULL, retry_after=now() WHERE id=$1`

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
