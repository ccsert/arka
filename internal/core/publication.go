package core

import (
	"context"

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
	return withPublicationEvents(ctx, id, func(ctx context.Context) error {
		if writer, ok := k.store.(interface {
			WithAssetWrite(context.Context, domain.RepoID, func(context.Context) error) error
		}); ok && singleAsset {
			return writer.WithAssetWrite(ctx, id, write)
		}
		return domain.Publish(ctx, k.store, id, write)
	})
}

func withPublicationEvents(ctx context.Context, id domain.RepoID, transact func(context.Context) error) error {
	pending := &publicationEvents{repo: id, request: ctx}
	err := transact(context.WithValue(ctx, afterCommitKey{}, pending))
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
// transaction, then checks preconditions and commits the catalog. The optional
// finalizer sees all prepared writes and can still abort the transaction.
func (k *Kernel) WithPreparedPublication(ctx context.Context, id domain.RepoID, requests []spi.PutAssetRequest, check, finalize func(context.Context) error) error {
	prepared := make([]func(context.Context) (domain.Asset, error), len(requests))
	for i, req := range requests {
		if req.Repository.ID != id {
			return domain.InvalidState("cross-repository publication")
		}
		commit, err := k.PrepareAsset(ctx, req)
		if err != nil {
			return err
		}
		prepared[i] = commit
	}
	return k.runPublication(ctx, id, true, func(ctx context.Context) error {
		if err := check(ctx); err != nil {
			return err
		}
		for _, commit := range prepared {
			if _, err := commit(ctx); err != nil {
				return err
			}
		}
		if finalize != nil {
			return finalize(ctx)
		}
		return nil
	})
}

// PrepareAsset completes object storage I/O before returning a catalog-only
// commit function. The caller can join multiple prepared assets in one publication.
func (k *Kernel) PrepareAsset(ctx context.Context, req spi.PutAssetRequest) (func(context.Context) (domain.Asset, error), error) {
	return k.prepareAsset(ctx, req, false)
}

func (k *Kernel) prepareAsset(ctx context.Context, req spi.PutAssetRequest, reindexMetadata bool) (func(context.Context) (domain.Asset, error), error) {
	blob, err := k.preparePublicationAsset(ctx, req)
	if err != nil {
		return nil, err
	}
	req.Body = nil
	return func(ctx context.Context) (saved domain.Asset, err error) {
		err = k.runPublication(ctx, req.Repository.ID, true, func(ctx context.Context) error {
			saved, err = k.recordAsset(ctx, req, blob, reindexMetadata)
			return err
		})
		return saved, err
	}, nil
}

func (k *Kernel) preparePublicationAsset(ctx context.Context, req spi.PutAssetRequest) (domain.Blob, error) {
	if err := req.Repository.CheckWrite(); err != nil {
		return domain.Blob{}, err
	}
	if !req.IsProxyCache {
		if err := k.authorizeAssetMutation(ctx, req.Repository, req.RelPath, req.Coordinate); err != nil {
			return domain.Blob{}, err
		}
	}
	bs, err := k.blobStoreForPool(ctx, req.Repository.PoolID)
	if err != nil {
		return domain.Blob{}, err
	}
	blob, err := k.putAssetBlob(ctx, bs, req)
	if err != nil {
		return domain.Blob{}, err
	}
	if req.IsProxyCache {
		if err := k.authorizeProxyPath(ctx, req.Repository, req.RelPath); err != nil {
			return domain.Blob{}, err
		}
	}
	// The catalog foreign key rejects a generation reclaimed after this check.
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
