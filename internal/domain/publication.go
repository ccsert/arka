package domain

import "context"

// Publisher commits all logical assets of a single protocol publication together.
type Publisher interface {
	WithPublication(context.Context, RepoID, func(context.Context) error) error
}

func Publish(ctx context.Context, runtime any, repo RepoID, write func(context.Context) error) error {
	if p, ok := runtime.(Publisher); ok {
		return p.WithPublication(ctx, repo, write)
	}
	return write(ctx)
}
