package spi

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
)

type assetMutationSourceKey struct{}

type assetMutationSource struct {
	repoID domain.RepoID
	path   string
}

// WithAssetMutationSource binds a format driver's derived writes to the
// repository and logical asset that authorize them. The kernel still checks
// the current principal's write grant for that path.
func WithAssetMutationSource(ctx context.Context, repoID domain.RepoID, path string) context.Context {
	return context.WithValue(ctx, assetMutationSourceKey{}, assetMutationSource{repoID, path})
}

func AssetMutationSource(ctx context.Context, repoID domain.RepoID) (string, bool) {
	source, ok := ctx.Value(assetMutationSourceKey{}).(assetMutationSource)
	return source.path, ok && source.repoID == repoID
}
