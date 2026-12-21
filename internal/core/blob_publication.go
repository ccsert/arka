package core

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

// A staged generation owns a durable write intent until the caller publishes it
// or releases it for reclamation. Existing generations need no intent.
type stagedBlobWrite struct {
	blob                 domain.Blob
	missing              *domain.Blob
	writer               spi.BlobWriteStore
	ctx                  context.Context
	finishLease, release func()
}

func (w stagedBlobWrite) commit(ctx context.Context, register func(context.Context, domain.Blob, *domain.Blob) (domain.Blob, error)) (domain.Blob, error) {
	if w.writer == nil {
		return w.blob, nil
	}
	// Stop renewal before the registration can consume the intent.
	w.finishLease()
	if cause := context.Cause(w.ctx); cause != nil {
		return domain.Blob{}, putBlobError(cause)
	}
	return register(ctx, w.blob, w.missing)
}

func (w stagedBlobWrite) close(ctx context.Context, abandon bool) {
	if w.writer == nil {
		return
	}
	w.release()
	if abandon {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		w.confirmUnpublished(cleanup)
	}
}

func (w stagedBlobWrite) confirmUnpublished(ctx context.Context) {
	if w.writer != nil {
		_ = w.writer.ConfirmUnpublishedBlobWrite(ctx, w.blob.ID)
	}
}

func checkedBlobDigest(req spi.PutAssetRequest, d spi.BlobDigest) (domain.Blob, error) {
	if req.ExpectedSHA256 != "" && !strings.EqualFold(req.ExpectedSHA256, d.SHA256) {
		return domain.Blob{}, domain.ChecksumMismatch(fmt.Sprintf("sha256 mismatch: expected %s, got %s", req.ExpectedSHA256, d.SHA256))
	}
	if req.ExpectedSHA1 != "" && !strings.EqualFold(req.ExpectedSHA1, d.SHA1) {
		return domain.Blob{}, domain.ChecksumMismatch(fmt.Sprintf("sha1 mismatch: expected %s, got %s", req.ExpectedSHA1, d.SHA1))
	}
	if req.ExpectedMD5 != "" && !strings.EqualFold(req.ExpectedMD5, d.MD5) {
		return domain.Blob{}, domain.ChecksumMismatch(fmt.Sprintf("md5 mismatch: expected %s, got %s", req.ExpectedMD5, d.MD5))
	}
	return domain.Blob{ID: domain.NewBlobID(), PoolID: req.Repository.PoolID, SHA256: d.SHA256, SHA512: d.SHA512, SHA1: d.SHA1, MD5: d.MD5, SizeBytes: d.SizeBytes}, nil
}

func (k *Kernel) putAssetBlob(ctx context.Context, bs spi.BlobStore, req spi.PutAssetRequest) (domain.Blob, error) {
	writer, managed := k.store.(spi.BlobWriteStore)
	if !managed {
		digest, err := bs.Put(ctx, req.Body)
		if err != nil {
			return domain.Blob{}, putBlobError(err)
		}
		blob, err := checkedBlobDigest(req, digest)
		if err != nil {
			return domain.Blob{}, err
		}
		return k.store.UpsertBlob(ctx, blob)
	}
	if copy, ok := ctx.Value(migrationCopyKey{}).(migrationCopyRequest); ok {
		copier, supported := bs.(spi.VerifiedMigrationBlobCopier)
		if !supported || copier.MigrationCopyIdentity() != copy.identity || copy.path != req.RelPath || copy.repo != req.Repository.ID || copy.object.SHA256 != req.ExpectedSHA256 || req.ExpectedSHA1 != "" || req.ExpectedMD5 != "" {
			return domain.Blob{}, domain.InvalidState("migration copy scope changed before publication")
		}
		bs = migrationKeyedCopyStore{BlobStore: bs, copier: copier, object: copy.object}
	}
	staged, err := k.stageBlobWrite(ctx, writer, bs, req)
	if err != nil {
		return domain.Blob{}, err
	}
	if copy, ok := ctx.Value(migrationCopyKey{}).(migrationCopyRequest); ok && staged.blob.SizeBytes != copy.object.Size {
		staged.close(ctx, true)
		return domain.Blob{}, domain.ChecksumMismatch("registered blob length does not match migration inventory")
	}
	blob, err := staged.commit(staged.ctx, writer.CommitBlobWrite)
	staged.close(ctx, err != nil)
	return blob, err
}

func (k *Kernel) stageBlobWrite(ctx context.Context, writer spi.BlobWriteStore, bs spi.BlobStore, req spi.PutAssetRequest) (stagedBlobWrite, error) {
	keyed, ok := bs.(spi.KeyedBlobStore)
	if !ok {
		return stagedBlobWrite{}, domain.InvalidState("blob storage does not support immutable object keys")
	}
	limited, stopLimit := context.WithTimeout(ctx, spi.BlobWriteMaxDuration)
	writeCtx, stopWrite := context.WithCancelCause(limited)
	stopShutdown := context.AfterFunc(k.bgCtx, func() { stopWrite(context.Canceled) })
	leaseCtx, stopLease := context.WithCancel(writeCtx)
	var heartbeatDone <-chan struct{}
	finishLease := func() {
		stopLease()
		if heartbeatDone != nil {
			<-heartbeatDone
		}
	}
	release := func() {
		finishLease()
		stopShutdown()
		stopWrite(nil)
		stopLimit()
	}

	var blob domain.Blob
	var missing *domain.Blob
	var fresh bool
	digest, err := keyed.PutWithKey(writeCtx, req.Body, func(digest spi.BlobDigest) (string, error) {
		candidate, err := checkedBlobDigest(req, digest)
		if err != nil {
			return "", err
		}
		candidate.StorageKey = candidate.SHA256 + strings.ReplaceAll(candidate.ID.String(), "-", "")
		blob, err = writer.PrepareBlobWrite(writeCtx, candidate, nil)
		if err != nil {
			return "", err
		}
		if blob.ID != candidate.ID {
			exists, err := bs.Exists(writeCtx, blob.ObjectKey())
			if err != nil {
				return "", domain.StorageError("verify existing blob bytes", err)
			}
			if exists {
				return "", nil
			}
			observed := blob
			missing = &observed
			blob, err = writer.PrepareBlobWrite(writeCtx, candidate, missing)
			if err != nil || blob.ID != candidate.ID {
				return "", err
			}
		}
		k.bgMu.Lock()
		defer k.bgMu.Unlock()
		if err := k.bgCtx.Err(); err != nil {
			return "", err
		}
		fresh = true
		done := make(chan struct{})
		heartbeatDone = done
		k.bgWG.Go(func() {
			defer close(done)
			ticker := time.NewTicker(k.blobWriteRenewInterval)
			defer ticker.Stop()
			if err := renewBlobWriteLease(leaseCtx, writer, candidate.ID, ticker.C); err != nil && leaseCtx.Err() == nil {
				stopWrite(err)
			}
		})
		return candidate.StorageKey, nil
	})
	if err != nil {
		// A storage error after handing off the key may still have committed bytes.
		// Leave the inactive intent for GC to reclaim after the quiet interval.
		cause := context.Cause(writeCtx)
		release()
		if cause != nil {
			return stagedBlobWrite{}, putBlobError(cause)
		}
		return stagedBlobWrite{}, putBlobError(err)
	}
	if !fresh {
		release()
		return stagedBlobWrite{blob: blob}, nil
	}
	blob.SHA1, blob.SHA512, blob.MD5 = digest.SHA1, digest.SHA512, digest.MD5
	return stagedBlobWrite{blob: blob, missing: missing, writer: writer, ctx: writeCtx, finishLease: finishLease, release: release}, nil
}

func renewBlobWriteLease(ctx context.Context, writer spi.BlobWriteStore, id domain.BlobID, ticks <-chan time.Time) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticks:
			renewCtx, cancel := context.WithTimeout(ctx, spi.BlobWriteLease/3)
			err := writer.RenewBlobWriteLease(renewCtx, id)
			cancel()
			if err != nil {
				return err
			}
		}
	}
}

func putBlobError(err error) error {
	if de, ok := domain.AsError(err); ok {
		return de
	}
	return domain.StorageError("store blob bytes", err)
}
