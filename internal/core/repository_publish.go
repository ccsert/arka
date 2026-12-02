package core

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (k *Kernel) IssueRepositoryPublishToken(ctx context.Context, repo domain.Repository, userID domain.UserID, nonce [32]byte) (string, error) {
	if k.auth == nil {
		return "", domain.Unauthorized("publication login unavailable")
	}
	token, err := k.auth.IssueRepositoryPublishToken(ctx, repo, userID, nonce)
	if err == nil {
		k.emit(ctx, domain.Principal{Authenticated: true, UserID: userID}, "repository.publish.login", "repository", repo.ID.String(), "success", nil, repo)
	}
	return token, err
}

var _ spi.RepositoryPublishTokenIssuer = (*Kernel)(nil)
