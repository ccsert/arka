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

type batchArtifactStore struct {
	spi.Store
	coords map[domain.ArtifactID]domain.Artifact
	calls  int
}

func (s *batchArtifactStore) TreeCoordinates(_ context.Context, _ domain.RepoID, ids []domain.ArtifactID) (map[domain.ArtifactID]domain.Artifact, error) {
	s.calls++
	out := make(map[domain.ArtifactID]domain.Artifact, len(ids))
	for _, id := range ids {
		if art, ok := s.coords[id]; ok {
			out[id] = art
		}
	}
	return out, nil
}

func TestKernelGetAssetArtifactsBatchesTreeCoordinates(t *testing.T) {
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "hosted", Format: "test", Type: domain.RepoTypeHosted, Online: true, AnonymousRead: true}
	art1 := domain.Artifact{ID: domain.NewArtifactID(), RepoID: repo.ID, Name: "team/app", Version: "1"}
	art2 := domain.Artifact{ID: domain.NewArtifactID(), RepoID: repo.ID, Name: "team/lib", Version: "2"}
	store := &batchArtifactStore{coords: map[domain.ArtifactID]domain.Artifact{art1.ID: art1, art2.ID: art2}}
	k := NewKernel(KernelOptions{Store: store, Auth: auth.NewService(store, "batch-artifacts-key", 0)})

	a1 := domain.Asset{ID: domain.NewAssetID(), RepoID: repo.ID, ArtifactID: &art1.ID, Path: "manifests/sha256/1"}
	a2 := domain.Asset{ID: domain.NewAssetID(), RepoID: repo.ID, ArtifactID: &art1.ID, Path: "manifests/sha256/2"}
	a3 := domain.Asset{ID: domain.NewAssetID(), RepoID: repo.ID, ArtifactID: &art2.ID, Path: "manifests/sha256/3"}
	other := domain.Asset{ID: domain.NewAssetID(), RepoID: domain.NewRepoID(), ArtifactID: &art2.ID, Path: "manifests/sha256/4"}

	got, err := k.GetAssetArtifacts(t.Context(), repo, []domain.Asset{a1, a2, a3, other})
	if err != nil {
		t.Fatal(err)
	}
	if store.calls != 1 {
		t.Fatalf("expected 1 batched TreeCoordinates call, got %d", store.calls)
	}
	if len(got) != 3 || got[a1.ID].Name != "team/app" || got[a2.ID].Name != "team/app" || got[a3.ID].Name != "team/lib" {
		t.Fatalf("unexpected batched artifacts: %+v", got)
	}
}
