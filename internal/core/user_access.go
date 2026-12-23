package core

import (
	"context"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type AccessSource struct {
	GrantID                      domain.GrantID
	SelectorID                   *domain.SelectorID
	Kind, Team, Prefix, Selector string
	Permission                   domain.Permission
}

type UserRepositoryAccess struct {
	ID       domain.RepoID
	Name     string
	Writable bool
	Sources  []AccessSource
}

type UserAccessPage struct {
	PublicOnly int64
	Disabled   bool
	Items      []UserRepositoryAccess
	Total      int
}

type accessDirectory interface {
	spi.RepositoryDirectoryStore
	spi.TeamStore
	spi.RBACGrantStore
}

// UserAccess explains online data access for an account, without impersonating
// it, reading file contents or evaluating any individual credential.
func (k *Kernel) UserAccess(ctx context.Context, actor domain.Principal, id domain.UserID, query, path string, limit, offset int, assignedOnly bool) (UserAccessPage, error) {
	var page UserAccessPage
	if err := auth.RequireAdmin(actor); err != nil {
		return page, err
	}
	if id.IsZero() || !auth.ValidResourcePath(path) || strings.HasPrefix(path, "/") || limit < 1 || limit > 100 || offset < 0 {
		return page, domain.InvalidInput("invalid user, repository-relative path or pagination")
	}
	store, ok := k.store.(accessDirectory)
	if !ok {
		return page, domain.InvalidState("repository access directory unavailable")
	}
	err := k.withReadSnapshot(ctx, func(ctx context.Context) error {
		user, err := k.store.GetUser(ctx, id)
		if err != nil {
			return err
		}
		if user.Disabled {
			page.Disabled = true
			return nil
		}
		teams, err := store.ListUserTeams(ctx, id)
		if err != nil {
			return err
		}
		var admins []AccessSource
		if user.Role == domain.RoleAdmin {
			admins = append(admins, AccessSource{Kind: "platformAdmin", Permission: domain.PermAdmin})
		}
		names := make(map[domain.TeamID]string, len(teams))
		for _, team := range teams {
			names[team.ID] = team.Name
			if team.Role == domain.RoleAdmin {
				admins = append(admins, AccessSource{Kind: "teamAdmin", Team: team.Name, Permission: domain.PermAdmin})
			}
		}
		repos, err := store.ListRepositoryDirectoryCandidates(ctx, spi.RepositoryDirectoryFilters{Query: strings.TrimSpace(query)})
		if err != nil {
			return err
		}
		ctx, err = k.directoryContext(ctx, domain.Principal{Authenticated: true, UserID: id}, repos)
		if err != nil {
			return err
		}
		for _, repo := range repos {
			if !repo.Online {
				continue
			}
			grants, err := store.ListEffectiveUserRepoGrants(ctx, id, repo.ID)
			if err != nil {
				return err
			}
			scope := auth.ResourceScope{RepoDiscoveryOnly: true}
			if path != "" {
				scope = k.AssetScope(repo, path, nil)
			}
			matches, err := auth.MatchingReadGrants(grants, repo.Format, scope)
			if err != nil {
				return err
			}
			if len(admins) == 0 && len(matches) == 0 {
				if !repo.AnonymousRead {
					continue
				}
				page.PublicOnly++
				if assignedOnly {
					continue
				}
			}
			page.Total++
			if page.Total <= offset || len(page.Items) >= limit {
				continue
			}
			row := UserRepositoryAccess{ID: repo.ID, Name: repo.Name, Sources: append([]AccessSource(nil), admins...)}
			if repo.AnonymousRead {
				row.Sources = append(row.Sources, AccessSource{Kind: "anonymous", Permission: domain.PermRead})
			}
			for _, g := range matches {
				source := AccessSource{GrantID: g.ID, SelectorID: g.SelectorID, Kind: "user", Permission: g.Permission, Prefix: g.PathPrefix, Selector: g.SelectorExpression}
				if g.TeamID != nil {
					source.Kind, source.Team = "team", names[*g.TeamID]
				}
				row.Sources = append(row.Sources, source)
			}
			for _, source := range row.Sources {
				if source.Permission == domain.PermWrite || source.Permission == domain.PermAdmin {
					row.Writable = repo.Type == domain.RepoTypeHosted && repo.CheckWrite() == nil
					break
				}
			}
			page.Items = append(page.Items, row)
		}
		return nil
	})
	if err != nil {
		return UserAccessPage{}, err
	}
	return page, nil
}
