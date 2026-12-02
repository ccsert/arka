package core

import (
	"context"
	"encoding/hex"
	"slices"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (k *Kernel) buildStore(actor domain.Principal) (spi.BuildStore, error) {
	if !actor.Authenticated || actor.UserID.IsZero() {
		return nil, domain.Unauthorized("authentication required")
	}
	store, ok := k.store.(spi.BuildStore)
	if !ok {
		return nil, domain.InvalidState("builds are unavailable")
	}
	return store, nil
}

func validBuildSHA256(digest string) bool {
	if len(digest) != 64 {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}

func validateBuild(b domain.Build) error {
	for _, value := range []string{b.Name, b.Number, b.Status} {
		if strings.TrimSpace(value) == "" || strings.ContainsRune(value, 0) {
			return domain.InvalidInput("build name, number and status are required")
		}
	}
	if len(b.Artifacts) == 0 {
		return domain.InvalidInput("a build must reference at least one produced asset")
	}
	for _, a := range b.Artifacts {
		if a.RepositoryID.IsZero() || (a.AssetID == nil && a.Path == "") || (a.SHA256 != "" && !validBuildSHA256(a.SHA256)) {
			return domain.InvalidInput("invalid build artifact reference")
		}
	}
	for _, d := range b.Dependencies {
		if d.Path == "" || strings.ContainsRune(d.Path, 0) || ((d.RepositoryID == nil || d.SHA256 != "") && !validBuildSHA256(d.SHA256)) {
			return domain.InvalidInput("invalid build dependency path or SHA-256; external dependencies require SHA-256")
		}
	}
	return domain.ValidateProperties(b.Properties)
}

func (k *Kernel) CreateBuild(ctx context.Context, actor domain.Principal, b domain.Build) (domain.Build, error) {
	store, err := k.buildStore(actor)
	if err != nil {
		return domain.Build{}, err
	}
	if err := validateBuild(b); err != nil {
		return domain.Build{}, err
	}
	repos := make([]domain.RepoID, 0, len(b.Artifacts)+len(b.Dependencies))
	for _, a := range b.Artifacts {
		repos = append(repos, a.RepositoryID)
	}
	b.RepositoryDependencyCount = 0
	for i := range b.Dependencies {
		if id := b.Dependencies[i].RepositoryID; id != nil {
			repos = append(repos, *id)
			b.RepositoryDependencyCount++
		}
		b.Dependencies[i].SHA256 = strings.ToLower(b.Dependencies[i].SHA256)
	}
	b.ID, b.CreatedBy, b.ArtifactCount = domain.NewBuildID(), &actor.UserID, len(b.Artifacts)
	b.Promotions = nil
	var saved domain.Build
	err = withPublicationEvents(ctx, domain.RepoID{}, func(ctx context.Context) error {
		return store.WithBuildWrite(ctx, repos, domain.RepoID{}, func(ctx context.Context) error {
			seen := make(map[domain.AssetID]bool, len(b.Artifacts))
			for i, ref := range b.Artifacts {
				a, err := k.resolveBuildArtifact(ctx, store, actor, ref)
				if err != nil {
					return err
				}
				if seen[*a.AssetID] {
					return domain.InvalidInput("duplicate produced asset")
				}
				seen[*a.AssetID] = true
				b.Artifacts[i] = a
			}
			read := k.buildPathCheck(ctx, actor, domain.PermRead)
			for i := range b.Dependencies {
				d := &b.Dependencies[i]
				if d.RepositoryID == nil {
					continue
				}
				if err := read(*d.RepositoryID, d.Path); err != nil {
					return err
				}
				asset, err := k.store.GetAssetByPath(ctx, *d.RepositoryID, d.Path)
				if err != nil {
					return err
				}
				if d.SHA256 != "" && d.SHA256 != asset.SHA256 {
					return domain.InvalidInput("build dependency SHA-256 does not match the existing asset")
				}
				d.SHA256 = asset.SHA256
			}
			var err error
			saved, err = store.InsertBuild(ctx, b)
			if err != nil {
				return err
			}
			return k.publishBuild(ctx, actor, saved, repos)
		})
	})
	return saved, err
}

func (k *Kernel) publishBuild(ctx context.Context, actor domain.Principal, b domain.Build, repos []domain.RepoID) error {
	ev := spi.Event{Action: "build.published", Actor: actor.Username, ResourceType: "build", ResourceID: b.ID.String(), Outcome: "success"}
	seen := make(map[domain.RepoID]bool, len(repos))
	for _, id := range repos {
		if seen[id] {
			continue
		}
		seen[id] = true
		repo, err := k.store.GetRepository(ctx, id)
		if err != nil {
			return err
		}
		ev.RepositoryIDs = append(ev.RepositoryIDs, id.String())
		if !slices.Contains(ev.Formats, repo.Format) {
			ev.Formats = append(ev.Formats, repo.Format)
		}
	}
	detail := struct {
		BuildID       domain.BuildID `json:"buildId"`
		Name          string         `json:"name"`
		Number        string         `json:"number"`
		Status        string         `json:"status"`
		ArtifactCount int            `json:"artifactCount"`
		RepositoryIDs []string       `json:"repositoryIds"`
	}{b.ID, b.Name, b.Number, b.Status, b.ArtifactCount, ev.RepositoryIDs}
	return k.persistAuditedEvent(ctx, ev, ev.Action, detail)
}

func (k *Kernel) resolveBuildArtifact(ctx context.Context, store spi.BuildStore, actor domain.Principal, ref domain.BuildArtifact) (domain.BuildArtifact, error) {
	repo, err := k.store.GetRepository(ctx, ref.RepositoryID)
	if err != nil {
		return ref, err
	}
	access, err := k.auth.RepositoryAccess(ctx, actor, repo, domain.PermWrite)
	if err != nil {
		return ref, err
	}
	if !access(auth.ResourceScope{RepoDiscoveryOnly: true, DeferWriteToPutAsset: true}) {
		return ref, domain.Forbidden("insufficient repository permission")
	}
	var asset domain.Asset
	if ref.AssetID != nil {
		asset, err = store.GetAssetByID(ctx, *ref.AssetID)
	} else {
		if !access(k.AssetScope(repo, ref.Path, nil)) {
			return ref, domain.Forbidden("insufficient repository permission")
		}
		asset, err = k.store.GetAssetByPath(ctx, repo.ID, ref.Path)
	}
	if err != nil {
		return ref, err
	}
	if asset.RepoID != repo.ID {
		return ref, domain.NotFound("asset not found in build repository")
	}
	if !access(k.AssetScope(repo, asset.Path, nil)) {
		return ref, domain.Forbidden("insufficient repository permission")
	}
	if ref.Path != "" && ref.Path != asset.Path || ref.SHA256 != "" && !strings.EqualFold(ref.SHA256, asset.SHA256) {
		return ref, domain.Conflict("build artifact does not match the existing asset")
	}
	ref.AssetID, ref.Path, ref.SHA256, ref.SizeBytes = &asset.ID, asset.Path, asset.SHA256, asset.SizeBytes
	return ref, nil
}

type buildPathCheck func(domain.RepoID, string) error

func (k *Kernel) buildPathCheck(ctx context.Context, actor domain.Principal, perm domain.Permission) buildPathCheck {
	type repositoryAccess struct {
		repo  domain.Repository
		check func(auth.ResourceScope) bool
		err   error
	}
	cache := make(map[domain.RepoID]repositoryAccess)
	return func(id domain.RepoID, path string) error {
		access, found := cache[id]
		if !found {
			access.repo, access.err = k.store.GetRepository(ctx, id)
			if access.err == nil && !access.repo.Online {
				access.err = domain.Forbidden("build repository is offline")
			}
			if access.err == nil {
				access.check, access.err = k.auth.RepositoryAccess(ctx, actor, access.repo, perm)
			}
			cache[id] = access
		}
		if access.err != nil {
			return access.err
		}
		if !access.check(k.AssetScope(access.repo, path, nil)) {
			return domain.Forbidden("insufficient build repository permission")
		}
		return nil
	}
}

// History contains cross-repository information. A scoped reader must be able
// to see each affected path on both sides before the build is returned.
func authorizeBuild(actor domain.Principal, b domain.Build, perm domain.Permission, check buildPathCheck) error {
	if auth.RequireAdmin(actor) == nil {
		return nil
	}
	if b.ArtifactCount == 0 || len(b.Artifacts) != b.ArtifactCount {
		return domain.Forbidden("build artifact scope is no longer available")
	}
	for _, a := range b.Artifacts {
		if err := check(a.RepositoryID, a.Path); err != nil {
			return err
		}
	}
	if perm == domain.PermRead {
		repositoryDependencies := 0
		for _, d := range b.Dependencies {
			if d.RepositoryID != nil {
				repositoryDependencies++
				if err := check(*d.RepositoryID, d.Path); err != nil {
					return err
				}
			}
		}
		if repositoryDependencies != b.RepositoryDependencyCount {
			return domain.Forbidden("build dependency scope is no longer available")
		}
	}
	for _, p := range b.Promotions {
		found := false
		for _, a := range b.Artifacts {
			if a.RepositoryID != p.SourceRepositoryID {
				continue
			}
			found = true
			if err := check(p.TargetRepositoryID, a.Path); err != nil {
				return err
			}
		}
		if !found {
			return domain.Forbidden("build promotion target scope is no longer available")
		}
	}
	return nil
}

func (k *Kernel) GetBuild(ctx context.Context, actor domain.Principal, id domain.BuildID) (domain.Build, error) {
	store, err := k.buildStore(actor)
	if err != nil {
		return domain.Build{}, err
	}
	var b domain.Build
	err = k.withReadSnapshot(ctx, func(ctx context.Context) error {
		var err error
		b, err = store.GetBuild(ctx, id, false)
		if err != nil {
			return err
		}
		return authorizeBuild(actor, b, domain.PermRead, k.buildPathCheck(ctx, actor, domain.PermRead))
	})
	return b, err
}

func (k *Kernel) ListBuilds(ctx context.Context, actor domain.Principal, filter domain.BuildFilter, limit, offset int) ([]domain.Build, int64, error) {
	store, err := k.buildStore(actor)
	if err != nil {
		return nil, 0, err
	}
	if limit < 1 || limit > 200 || offset < 0 {
		return nil, 0, domain.InvalidInput("limit must be between 1 and 200 and offset must be non-negative")
	}
	items := make([]domain.Build, 0, limit)
	var total int64
	err = k.withReadSnapshot(ctx, func(ctx context.Context) error {
		check := k.buildPathCheck(ctx, actor, domain.PermRead)
		var after domain.BuildPosition
		for {
			const window = 100
			builds, err := store.ListBuildsAfter(ctx, filter, after, window)
			if err != nil {
				return err
			}
			for _, b := range builds {
				after = domain.BuildPosition{ID: b.ID, CreatedAt: b.CreatedAt}
				if err := authorizeBuild(actor, b, domain.PermRead, check); err != nil {
					if domain.IsCode(err, domain.ErrCodeForbidden) || domain.IsCode(err, domain.ErrCodeUnauthorized) || domain.IsCode(err, domain.ErrCodeNotFound) {
						continue
					}
					return err
				}
				if total >= int64(offset) && len(items) < limit {
					items = append(items, b)
				}
				total++
			}
			if len(builds) < window {
				return nil
			}
		}
	})
	return items, total, err
}

func (k *Kernel) DeleteBuild(ctx context.Context, actor domain.Principal, id domain.BuildID) error {
	store, err := k.buildStore(actor)
	if err != nil {
		return err
	}
	return store.WithBuildWrite(ctx, nil, domain.RepoID{}, func(ctx context.Context) error {
		b, err := store.GetBuild(ctx, id, true)
		if err != nil {
			return err
		}
		if err := authorizeBuild(actor, b, domain.PermRead, k.buildPathCheck(ctx, actor, domain.PermRead)); err != nil {
			return err
		}
		if err := authorizeBuild(actor, b, domain.PermWrite, k.buildPathCheck(ctx, actor, domain.PermWrite)); err != nil {
			return err
		}
		return store.DeleteBuild(ctx, id)
	})
}
