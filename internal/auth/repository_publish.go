package auth

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/google/uuid"
)

type repositoryPublishTokenStore interface {
	CreateRepositoryPublishToken(context.Context, domain.APIToken) error
}

func publicationRequest(r *http.Request) bool {
	return strings.HasPrefix(r.URL.Path, "/repository/") &&
		(r.Method == http.MethodPut || r.Method == http.MethodDelete || r.Method == http.MethodPost)
}

func (s *Service) IssueRepositoryPublishToken(ctx context.Context, repo domain.Repository, userID domain.UserID, nonce [32]byte) (string, error) {
	store, ok := s.store.(repositoryPublishTokenStore)
	if !ok || userID.IsZero() || repo.ID.IsZero() || repo.Type != domain.RepoTypeHosted || !repo.Online {
		return "", domain.Unauthorized("publication login unavailable")
	}
	user, err := s.store.GetUser(ctx, userID)
	if domain.IsCode(err, domain.ErrCodeNotFound) {
		return "", domain.Unauthorized("invalid publication identity")
	}
	if err != nil {
		return "", err
	}
	p, err := s.resolveEffectivePrincipal(ctx, user, "repository_publish")
	if err != nil || user.Disabled || p.Role == domain.RoleAdmin {
		return "", domain.Unauthorized("invalid publication identity")
	}
	p.PublishRepoID = repo.ID
	if err := s.AuthorizeRepositoryScope(ctx, p, repo, domain.PermWrite, ResourceScope{DeferWriteToPutAsset: true}); err != nil {
		return "", err
	}
	plain, prefix, hash, err := GenerateAPIToken()
	if err != nil {
		return "", err
	}
	// The signed nonce is globally single-use across replicas and repositories.
	tokenID := domain.TokenID{UUID: uuid.NewSHA1(uuid.NameSpaceOID, nonce[:])}
	expires := time.Now().Add(5 * time.Minute)
	err = store.CreateRepositoryPublishToken(ctx, domain.APIToken{ID: tokenID, UserID: userID, Name: "Native repository publish",
		TokenPrefix: domain.RepositoryPublishTokenPrefix + "_" + prefix, TokenHash: hash, Scopes: []string{repo.ID.String()}, ExpiresAt: &expires})
	if err != nil {
		return "", err
	}
	return plain, nil
}
