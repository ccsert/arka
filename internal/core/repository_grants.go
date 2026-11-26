package core

import (
	"context"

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
	if err := auth.RequireAdmin(actor); err != nil {
		return domain.Grant{}, err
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
	if err := auth.RequireAdmin(actor); err != nil {
		return err
	}
	if err := k.store.DeleteGrant(ctx, repoID, grantID); err != nil {
		return err
	}
	k.emit(ctx, actor, "repository.grant.delete", "repository_grant", grantID.String(), "success", grantAuditDetail{RepoID: repoID.String()})
	return nil
}
