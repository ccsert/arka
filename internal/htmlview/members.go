package htmlview

import (
	"context"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
)

// Members lists navigable repositories, never a union of their assets. Resolve
// every ancestor first, then keep the first authorized route to each leaf.
func Members(ctx context.Context, k *core.Kernel, group domain.Repository) ([]domain.Repository, error) {
	leaves, err := k.ResolveGroupMembers(k.ProtocolDiscoveryContext(ctx), group, auth.PrincipalFrom(ctx))
	if err != nil {
		return nil, err
	}
	seen := make(map[domain.RepoID]bool)
	unique := leaves[:0]
	for _, leaf := range leaves {
		if !seen[leaf.ID] {
			unique = append(unique, leaf)
			seen[leaf.ID] = true
		}
	}
	return unique, nil
}
