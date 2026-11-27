package core

import (
	"context"
	"github.com/ccsert/arka/internal/domain"
)

type afterCommitKey struct{}

func (k *Kernel) WithPublication(ctx context.Context, id domain.RepoID, write func(context.Context) error) error {
	if _, ok := ctx.Value(afterCommitKey{}).(*[]func()); ok {
		return write(ctx)
	}
	var events []func()
	err := domain.Publish(context.WithValue(ctx, afterCommitKey{}, &events), k.store, id, write)
	if err == nil {
		for _, event := range events {
			event()
		}
	}
	return err
}
