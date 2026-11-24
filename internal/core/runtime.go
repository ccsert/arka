package core

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

var _ spi.Runtime = (*Kernel)(nil)

func (k *Kernel) PutAsset(ctx context.Context, req spi.PutAssetRequest) (domain.Asset, error) {
	bs, err := k.blobStoreForPool(ctx, req.Repository.PoolID)
	if err != nil {
		return domain.Asset{}, err
	}
	digest, err := bs.Put(ctx, req.Body)
	if err != nil {
		return domain.Asset{}, domain.StorageError("store blob bytes", err)
	}
	if req.ExpectedSHA256 != "" && !strings.EqualFold(req.ExpectedSHA256, digest.SHA256) {
		return domain.Asset{}, domain.ChecksumMismatch(fmt.Sprintf("sha256 mismatch: expected %s, got %s", req.ExpectedSHA256, digest.SHA256))
	}
	if req.ExpectedSHA1 != "" && !strings.EqualFold(req.ExpectedSHA1, digest.SHA1) {
		return domain.Asset{}, domain.ChecksumMismatch(fmt.Sprintf("sha1 mismatch: expected %s, got %s", req.ExpectedSHA1, digest.SHA1))
	}
	if req.ExpectedMD5 != "" && !strings.EqualFold(req.ExpectedMD5, digest.MD5) {
		return domain.Asset{}, domain.ChecksumMismatch(fmt.Sprintf("md5 mismatch: expected %s, got %s", req.ExpectedMD5, digest.MD5))
	}

	blob, err := k.store.UpsertBlob(ctx, domain.Blob{
		ID:        domain.NewBlobID(),
		PoolID:    req.Repository.PoolID,
		SHA256:    digest.SHA256,
		SHA1:      digest.SHA1,
		MD5:       digest.MD5,
		SizeBytes: digest.SizeBytes,
	})
	if err != nil {
		return domain.Asset{}, err
	}

	var artifactID *domain.ArtifactID
	if req.Coordinate != nil && req.Coordinate.Name != "" {
		art, err := k.store.UpsertArtifact(ctx, domain.Artifact{
			ID:         domain.NewArtifactID(),
			RepoID:     req.Repository.ID,
			Namespace:  req.Coordinate.Namespace,
			Name:       req.Coordinate.Name,
			Version:    req.Coordinate.Version,
			Attributes: req.Coordinate.Attributes,
		})
		if err != nil {
			return domain.Asset{}, err
		}
		artifactID = &art.ID
	}

	contentType := req.ContentType
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	var cachedAt *time.Time
	if req.IsProxyCache {
		now := time.Now().UTC()
		cachedAt = &now
	}

	asset, err := k.store.UpsertAsset(ctx, domain.Asset{
		ID:           domain.NewAssetID(),
		RepoID:       req.Repository.ID,
		ArtifactID:   artifactID,
		BlobID:       blob.ID,
		Path:         req.RelPath,
		ContentType:  contentType,
		SizeBytes:    blob.SizeBytes,
		SHA256:       blob.SHA256,
		SHA1:         blob.SHA1,
		MD5:          blob.MD5,
		UpstreamETag: req.UpstreamETag,
		CachedAt:     cachedAt,
	})
	if err != nil {
		return domain.Asset{}, err
	}
	return asset, nil
}

func (k *Kernel) GetAsset(ctx context.Context, repo domain.Repository, relPath string) (domain.Asset, io.ReadCloser, error) {
	asset, err := k.store.GetAssetByPath(ctx, repo.ID, relPath)
	if err != nil {
		return domain.Asset{}, nil, err
	}
	bs, err := k.blobStoreForPool(ctx, repo.PoolID)
	if err != nil {
		return domain.Asset{}, nil, err
	}
	rc, err := bs.Open(ctx, asset.SHA256)
	if err != nil {
		return domain.Asset{}, nil, domain.StorageError("open blob stream", err)
	}
	return asset, rc, nil
}

func (k *Kernel) HeadAsset(ctx context.Context, repo domain.Repository, relPath string) (domain.Asset, error) {
	return k.store.GetAssetByPath(ctx, repo.ID, relPath)
}

func (k *Kernel) DeleteAsset(ctx context.Context, repo domain.Repository, relPath string) error {
	return k.store.DeleteAssetByPath(ctx, repo.ID, relPath)
}

func (k *Kernel) ListAssets(ctx context.Context, repoID domain.RepoID, prefix string, limit int) ([]domain.Asset, error) {
	items, _, err := k.store.ListAssets(ctx, repoID, prefix, limit, 0)
	return items, err
}

// ResolveGroupMembers returns ordered, online, and read-authorized member repositories (fail-closed).
func (k *Kernel) ResolveGroupMembers(ctx context.Context, group domain.Repository, principal domain.Principal) ([]domain.Repository, error) {
	if group.Type != domain.RepoTypeGroup {
		return nil, domain.InvalidInput("repository is not a group")
	}
	members := make([]domain.Repository, 0, len(group.MemberIDs))
	for _, mid := range group.MemberIDs {
		m, err := k.store.GetRepository(ctx, mid)
		if err != nil || !m.Online {
			continue
		}
		// Enforce per-member RBAC strictly (never fail-open).
		if k.auth.AuthorizeRepository(ctx, principal, m, domain.PermRead) != nil {
			continue
		}
		members = append(members, m)
	}
	return members, nil
}

func (k *Kernel) FetchUpstream(ctx context.Context, repo domain.Repository, relPath string) (*spi.UpstreamResponse, error) {
	if repo.Upstream == nil || repo.Upstream.URL == "" {
		return nil, domain.InvalidState("proxy repository has no upstream url configured")
	}
	targetURL := strings.TrimRight(repo.Upstream.URL, "/") + "/" + strings.TrimLeft(relPath, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, domain.UpstreamError("build upstream request", err)
	}
	if repo.Upstream.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+repo.Upstream.BearerToken)
	} else if repo.Upstream.Username != "" {
		req.SetBasicAuth(repo.Upstream.Username, repo.Upstream.Password)
	}
	resp, err := k.httpClient.Do(req)
	if err != nil {
		return nil, domain.UpstreamError("upstream request failed", err)
	}
	return &spi.UpstreamResponse{
		StatusCode:  resp.StatusCode,
		ContentType: resp.Header.Get("Content-Type"),
		ETag:        resp.Header.Get("ETag"),
		Body:        resp.Body,
	}, nil
}

func (k *Kernel) Authorize(ctx context.Context, principal domain.Principal, repo domain.Repository, perm domain.Permission) error {
	return k.auth.AuthorizeRepository(ctx, principal, repo, perm)
}

func (k *Kernel) PublishEvent(ctx context.Context, ev spi.Event) {
	k.events.Publish(ctx, ev)
}
