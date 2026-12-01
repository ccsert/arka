package core

import (
	"context"
	"testing"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
)

type assetArtifactTestStore struct {
	treeTestStore
	artifactReads int
}

func (s *assetArtifactTestStore) GetArtifactByID(_ context.Context, repo domain.RepoID, id domain.ArtifactID) (domain.Artifact, error) {
	s.artifactReads++
	return domain.Artifact{ID: id, RepoID: repo}, nil
}

func TestGetAssetArtifactEnforcesConcreteReadScope(t *testing.T) {
	repo := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeHosted, Online: true}
	artifactID := domain.NewArtifactID()
	asset := domain.Asset{RepoID: repo.ID, Path: "charts/demo-1.tgz", ArtifactID: &artifactID}
	store := &assetArtifactTestStore{treeTestStore: treeTestStore{repo: repo}}
	k := &Kernel{store: store, auth: auth.NewService(store, "", 0)}
	actor := domain.Principal{Authenticated: true, Role: domain.RoleMember, UserID: domain.NewUserID()}
	ctx := auth.WithPrincipal(t.Context(), actor)

	if _, err := k.GetAssetArtifact(ctx, repo, asset); !domain.IsCode(err, domain.ErrCodeForbidden) || store.artifactReads != 0 {
		t.Fatalf("read without a scope or grant: %v, artifact lookups = %d", err, store.artifactReads)
	}
	store.grant = &domain.Grant{Permission: domain.PermRead, PathPrefix: "other"}
	discovery := auth.WithResourceScope(ctx, auth.ResourceScope{RepoDiscoveryOnly: true})
	if _, err := k.GetAssetArtifact(discovery, repo, asset); !domain.IsCode(err, domain.ErrCodeForbidden) || store.artifactReads != 0 {
		t.Fatalf("read outside granted path: %v, artifact lookups = %d", err, store.artifactReads)
	}
	store.grant = &domain.Grant{Permission: domain.PermRead, PathPrefix: "charts"}
	artifact, err := k.GetAssetArtifact(ctx, repo, asset)
	if err != nil || artifact.ID != artifactID || store.artifactReads != 1 {
		t.Fatalf("read within granted path: %v, artifact = %+v, artifact lookups = %d", err, artifact, store.artifactReads)
	}
}
