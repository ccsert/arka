package core

import (
	"context"
	"slices"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

// BuildActions are hints for the detail page. Writes still reauthorize the
// actual build and paths in their own transaction.
type BuildActions struct {
	CanDelete bool
	Targets   []BuildPromotionTargets
}

type BuildPromotionTargets struct {
	Source  domain.RepoID
	Targets []domain.RepoID
}

func (k *Kernel) GetBuildWithActions(ctx context.Context, actor domain.Principal, id domain.BuildID) (domain.Build, BuildActions, error) {
	var b domain.Build
	var actions BuildActions
	err := k.withReadSnapshot(ctx, func(ctx context.Context) error {
		var err error
		b, err = k.GetBuild(ctx, actor, id)
		if err != nil {
			return err
		}
		if !auth.APITokenAllows(actor, domain.PermWrite) {
			return nil
		}
		actions.CanDelete = authorizeBuild(actor, b, domain.PermWrite, k.buildPathCheck(ctx, actor, domain.PermWrite)) == nil
		actions.Targets, err = k.buildPromotionTargets(ctx, actor, b)
		return err
	})
	return b, actions, err
}

// A build can span several sources. A target must accept every referenced
// path from the chosen source, even if a selector grants repository discovery.
func (k *Kernel) buildPromotionTargets(ctx context.Context, actor domain.Principal, b domain.Build) ([]BuildPromotionTargets, error) {
	if len(b.Artifacts) == 0 {
		return nil, nil
	}
	repos, err := k.directoryCandidates(ctx, spi.RepositoryDirectoryFilters{})
	if err != nil {
		return nil, err
	}
	ctx, err = k.directoryContext(ctx, actor, repos)
	if err != nil {
		return nil, err
	}
	sources := make(map[domain.RepoID][]string)
	for _, a := range b.Artifacts {
		sources[a.RepositoryID] = append(sources[a.RepositoryID], a.Path)
	}
	type targetAccess struct {
		repo  domain.Repository
		check func(auth.ResourceScope) bool
	}
	targets := make(map[string][]targetAccess)
	for _, repo := range repos {
		if !repo.Online || repo.Type != domain.RepoTypeHosted || repo.CheckWrite() != nil {
			continue
		}
		check, err := k.auth.RepositoryAccess(ctx, actor, repo, domain.PermWrite)
		if domain.IsCode(err, domain.ErrCodeForbidden) || domain.IsCode(err, domain.ErrCodeUnauthorized) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if check(auth.ResourceScope{DeferWriteToPutAsset: true}) {
			targets[repo.Format] = append(targets[repo.Format], targetAccess{repo, check})
		}
	}
	var out []BuildPromotionTargets
	for _, repo := range repos {
		paths := sources[repo.ID]
		if !repo.Online || len(paths) == 0 {
			continue
		}
		group := BuildPromotionTargets{Source: repo.ID}
		for _, target := range targets[repo.Format] {
			if target.repo.ID == repo.ID {
				continue
			}
			if target.check(auth.ResourceScope{}) || !slices.ContainsFunc(paths, func(path string) bool {
				return !target.check(k.AssetScope(target.repo, path, nil))
			}) {
				group.Targets = append(group.Targets, target.repo.ID)
			}
		}
		if len(group.Targets) > 0 {
			out = append(out, group)
		}
	}
	return out, nil
}
