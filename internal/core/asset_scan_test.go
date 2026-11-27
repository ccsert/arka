package core

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type orderedAssetFixture struct {
	spi.Store
	repo  domain.Repository
	paths []string
}

func (f orderedAssetFixture) GetRepository(context.Context, domain.RepoID) (domain.Repository, error) {
	return f.repo, nil
}
func (f orderedAssetFixture) ScanAssetsAfter(_ context.Context, id domain.RepoID, _, after string, limit int) ([]domain.Asset, error) {
	start := 0
	if after != "" {
		at, ok := slices.BinarySearch(f.paths, after)
		if !ok {
			return nil, fmt.Errorf("unexpected cursor %q", after)
		}
		start = at + 1
	}
	var result []domain.Asset
	for _, path := range f.paths[start:min(start+limit, len(f.paths))] {
		result = append(result, domain.Asset{RepoID: id, Path: path})
	}
	return result, nil
}

func TestProtocolAssetScanBoundaries(t *testing.T) {
	f := orderedAssetFixture{repo: domain.Repository{ID: domain.NewRepoID(), Online: true, AnonymousRead: true}}
	for i := 1; i <= 10001; i++ {
		f.paths = append(f.paths, fmt.Sprintf("path/%05d", i))
	}
	k := NewKernel(KernelOptions{Store: f})
	for _, n := range []int{51, 201, 10001} {
		for _, ctx := range []context.Context{t.Context(), auth.WithResourceScope(t.Context(), auth.ResourceScope{RepoDiscoveryOnly: true})} {
			items, err := k.ListAssets(ctx, f.repo.ID, "", n)
			if err != nil || len(items) != n || items[n-1].Path != f.paths[n-1] {
				t.Fatalf("limit %d: got %d, err %v", n, len(items), err)
			}
		}
	}
}
