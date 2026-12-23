package core

import (
	"context"
	"slices"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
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
	repo, err := k.store.GetRepository(ctx, grant.RepoID)
	if err != nil {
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
	k.emit(ctx, actor, "repository.grant.upsert", "repository_grant", out.ID.String(), "success", detail, repo)
	return out, nil
}

func (k *Kernel) DeleteRepositoryGrant(ctx context.Context, actor domain.Principal, repoID domain.RepoID, grantID domain.GrantID) error {
	if err := k.RequireRepositoryAdmin(ctx, actor, repoID); err != nil {
		return err
	}
	repo, err := k.store.GetRepository(ctx, repoID)
	if err != nil {
		return err
	}
	if err := k.store.DeleteGrant(ctx, repoID, grantID); err != nil {
		return err
	}
	k.emit(ctx, actor, "repository.grant.delete", "repository_grant", grantID.String(), "success", grantAuditDetail{RepoID: repoID.String()}, repo)
	return nil
}

func (k *Kernel) Capabilities(ctx context.Context, p domain.Principal) ([]string, error) {
	if !p.Authenticated {
		return []string{}, nil
	}
	var caps []string
	if p.Role == domain.RoleAdmin {
		caps = domain.PlatformCapabilities()
	} else if !p.UserID.IsZero() {
		if authority, ok := k.store.(interface {
			UserCapabilities(context.Context, domain.UserID) ([]string, error)
		}); ok {
			var err error
			caps, err = authority.UserCapabilities(ctx, p.UserID)
			if err != nil {
				return nil, err
			}
		}
	}
	if len(caps) == 0 {
		return []string{}, nil
	}
	if p.APITokenPermission == "" {
		return caps, nil
	}
	filtered := make([]string, 0, len(caps))
	for _, cap := range caps {
		if auth.APITokenAllowsCapability(p, cap) {
			filtered = append(filtered, cap)
		}
	}
	return filtered, nil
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

func (k *Kernel) ReviewRepositoryGrants(ctx context.Context, actor domain.Principal, b domain.GrantBatch, apply bool) ([]domain.GrantReview, error) {
	if err := auth.RequireAdmin(actor); err != nil {
		return nil, err
	}
	store, ok := k.store.(spi.GrantBatchStore)
	if !ok {
		return nil, domain.InvalidState("batch grants unavailable")
	}
	prefix, err := auth.NormalizePathPrefix(b.PathPrefix)
	if err != nil || prefix != b.PathPrefix || b.Permission == domain.PermAdmin && prefix != "" {
		return nil, domain.InvalidInput("use a normalized prefix; repository administration requires an unscoped grant")
	}
	if (b.UserID == nil) == (b.TeamID == nil) || b.Permission != "" && !b.Permission.Valid() || len(b.Targets) == 0 || len(b.Targets) > 100 {
		return nil, domain.InvalidInput("invalid grant batch")
	}
	if b.SelectorID != nil && (b.Permission != "" || len(b.Targets) != 1 || apply && (b.Targets[0].GrantID.IsZero() || b.Targets[0].ImpactRevision == "")) {
		return nil, domain.InvalidInput("selector revocation requires one reviewed grant and its impact revision")
	}
	rows, err := store.ReviewRepositoryGrants(ctx, b, apply)
	if err != nil {
		return nil, err
	}
	if apply {
		for _, row := range rows {
			if row.Before == b.Permission {
				continue
			}
			action := "repository.grant.upsert"
			if b.Permission == "" {
				action = "repository.grant.delete"
			}
			detail := grantAuditDetail{RepoID: row.RepoID.String(), PathPrefix: b.PathPrefix, Permission: string(b.Permission)}
			if b.UserID != nil {
				detail.UserID = b.UserID.String()
			} else {
				detail.TeamID = b.TeamID.String()
			}
			k.emit(ctx, actor, action, "repository_grant", row.GrantID.String(), "success", detail, domain.Repository{ID: row.RepoID, Name: row.RepoName, Format: row.Format})
		}
	}
	return rows, nil
}
