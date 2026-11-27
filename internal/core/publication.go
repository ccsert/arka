package core

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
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
