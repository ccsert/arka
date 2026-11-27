package core

import (
	"context"
	"slices"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
)

type grantAuditDetail struct {
	RepoID     string `json:"repoId"`
	UserID     string `json:"userId,omitempty"`
	TeamID     string `json:"teamId,omitempty"`
	Permission string `json:"permission,omitempty"`
	PathPrefix string `json:"pathPrefix,omitempty"`
}

func (k *Kernel) UpsertRepositoryGrant(ctx context.Context, actor domain.Principal, grant domain.Grant) (domain.Grant, error) {
	if err := k.RequireRepositoryAdmin(ctx, actor, grant.RepoID); err != nil {
		return domain.Grant{}, err
	}
	if grant.Permission == domain.PermAdmin && (grant.SelectorID != nil || grant.PathPrefix != "") {
		return domain.Grant{}, domain.InvalidInput("repository administration requires an unscoped grant")
	}
	out, err := k.store.UpsertGrant(ctx, grant)
	if err != nil {
		return out, err
	}
	detail := grantAuditDetail{RepoID: out.RepoID.String(), Permission: string(out.Permission), PathPrefix: out.PathPrefix}
	if out.UserID != nil {
		detail.UserID = out.UserID.String()
	}
	if out.TeamID != nil {
		detail.TeamID = out.TeamID.String()
	}
	k.emit(ctx, actor, "repository.grant.upsert", "repository_grant", out.ID.String(), "success", detail)
	return out, nil
}

func (k *Kernel) DeleteRepositoryGrant(ctx context.Context, actor domain.Principal, repoID domain.RepoID, grantID domain.GrantID) error {
	if err := k.RequireRepositoryAdmin(ctx, actor, repoID); err != nil {
		return err
	}
	if err := k.store.DeleteGrant(ctx, repoID, grantID); err != nil {
		return err
	}
	k.emit(ctx, actor, "repository.grant.delete", "repository_grant", grantID.String(), "success", grantAuditDetail{RepoID: repoID.String()})
	return nil
}

func (k *Kernel) Capabilities(ctx context.Context, p domain.Principal) ([]string, error) {
	if !p.Authenticated {
		return []string{}, nil
	}
	if p.Role == domain.RoleAdmin {
		return domain.PlatformCapabilities(), nil
	}
	if p.UserID.IsZero() {
		return []string{}, nil
	}
	authority, ok := k.store.(interface {
		UserCapabilities(context.Context, domain.UserID) ([]string, error)
	})
	if !ok {
		return []string{}, nil
	}
	return authority.UserCapabilities(ctx, p.UserID)
}
func (k *Kernel) RequireCapability(ctx context.Context, p domain.Principal, cap string) error {
	if err := auth.RequireAdmin(p); err == nil || cap == "" || !p.Authenticated {
		return err
	}
	caps, err := k.Capabilities(ctx, p)
	if err != nil {
		return err
	}
	if !slices.Contains(caps, cap) {
		return domain.Forbidden("missing platform capability " + cap)
	}
	return nil
}
func (k *Kernel) RequireRepositoryAdmin(ctx context.Context, p domain.Principal, id domain.RepoID) error {
	if err := k.RequireCapability(ctx, p, domain.CapRepoAdmin); err == nil || !domain.IsCode(err, domain.ErrCodeForbidden) {
		return err
	}
	if k.store == nil {
		return domain.Forbidden("repository administration permission required")
	}
	repo, err := k.store.GetRepository(ctx, id)
	if err != nil {
		return err
	}
	// Offline repositories still need administrators who can bring them online.
	repo.Online = true
	return k.auth.AuthorizeRepositoryScope(ctx, p, repo, domain.PermAdmin, auth.ResourceScope{})
}
