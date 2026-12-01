package core

import (
	"context"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

// Retain the request context, not the transaction context, for subscribers.
type publicationEvents struct {
	repo                domain.RepoID
	request             context.Context
	committed, rollback []func(context.Context)
}
type afterCommitKey struct{}

func (k *Kernel) WithPublication(ctx context.Context, id domain.RepoID, write func(context.Context) error) error {
	return k.runPublication(ctx, id, false, write)
}
func (k *Kernel) runPublication(ctx context.Context, id domain.RepoID, singleAsset bool, write func(context.Context) error) error {
	if pending, ok := ctx.Value(afterCommitKey{}).(*publicationEvents); ok {
		if pending.repo != id {
			return domain.InvalidState("cross-repository publication")
		}
		return write(ctx)
	}
	pending := &publicationEvents{repo: id, request: ctx}
	txCtx := context.WithValue(ctx, afterCommitKey{}, pending)
	txCtx = spi.WithPublicationEventMetadata(txCtx, auth.PrincipalFrom(ctx).Username, auth.RequestIDFrom(ctx))
	var err error
	if writer, ok := k.store.(interface {
		WithAssetWrite(context.Context, domain.RepoID, func(context.Context) error) error
	}); ok && singleAsset {
		err = writer.WithAssetWrite(txCtx, id, write)
	} else {
		err = domain.Publish(txCtx, k.store, id, write)
	}
	callbacks := pending.committed
	if err != nil {
		callbacks = pending.rollback
	}
	for _, event := range callbacks {
		event(pending.request)
	}
	return err
}

// WithPreparedPublication writes blob bytes before opening the repository
// transaction, then checks the caller's preconditions and commits the catalog.
func (k *Kernel) WithPreparedPublication(ctx context.Context, id domain.RepoID, requests []spi.PutAssetRequest, check func(context.Context) error) error {
	blobs := make([]domain.Blob, len(requests))
	for i, req := range requests {
		if req.Repository.ID != id {
			return domain.InvalidState("cross-repository publication")
		}
		blob, err := k.preparePublicationAsset(ctx, req)
		if err != nil {
			return err
		}
		blobs[i] = blob
	}
	return k.runPublication(ctx, id, true, func(ctx context.Context) error {
		if err := check(ctx); err != nil {
			return err
		}
		for i, req := range requests {
			if _, err := k.recordAsset(ctx, req, blobs[i]); err != nil {
				return err
			}
		}
		return nil
	})
}

func (k *Kernel) preparePublicationAsset(ctx context.Context, req spi.PutAssetRequest) (domain.Blob, error) {
	if err := req.Repository.CheckWrite(); err != nil {
		return domain.Blob{}, err
	}
	if err := k.authorizeAssetMutation(ctx, req.Repository, req.RelPath, req.Coordinate); err != nil {
		return domain.Blob{}, err
	}
	bs, err := k.blobStoreForPool(ctx, req.Repository.PoolID)
	if err != nil {
		return domain.Blob{}, err
	}
	blob, err := k.putAssetBlob(ctx, bs, req)
	if err != nil {
		return domain.Blob{}, err
	}
	exists, err := bs.Exists(ctx, blob.ObjectKey())
	if err != nil {
		return domain.Blob{}, domain.StorageError("verify published blob bytes", err)
	}
	if !exists {
		return domain.Blob{}, domain.Conflict("blob changed during publication, retry the upload")
	}
	return blob, nil
}
func afterPublication(ctx context.Context, onCommit bool, event func(context.Context)) {
	if pending, ok := ctx.Value(afterCommitKey{}).(*publicationEvents); ok {
		if onCommit {
			pending.committed = append(pending.committed, event)
		} else {
			pending.rollback = append(pending.rollback, event)
		}
		return
	}
	event(ctx)
}
