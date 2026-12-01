package core

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/observability"
	"github.com/ccsert/arka/internal/spi"
)

var (
	_ spi.Runtime               = (*Kernel)(nil)
	_ spi.AssetServerRuntime    = (*Kernel)(nil)
	_ spi.SmartProxyRuntime     = (*Kernel)(nil)
	_ spi.ProtocolSessionIssuer = (*Kernel)(nil)
)

func (k *Kernel) IssueProtocolSession(ctx context.Context, principal domain.Principal) (string, error) {
	if !principal.Authenticated || principal.UserID.IsZero() {
		return "", domain.Unauthorized("authentication required")
	}
	if principal.APITokenPermission != "" {
		return "", domain.Unauthorized("scoped API tokens cannot exchange for protocol sessions")
	}
	user, err := k.store.GetUser(ctx, principal.UserID)
	if err != nil || user.Disabled {
		return "", domain.Unauthorized("account unavailable")
	}
	token, _, err := k.auth.IssueSessionToken(user)
	if err != nil {
		return "", domain.Internal("issue protocol session", err)
	}
	return token, nil
}

func (k *Kernel) PutAsset(ctx context.Context, req spi.PutAssetRequest) (domain.Asset, error) {
	if err := req.Repository.CheckWrite(); err != nil {
		return domain.Asset{}, err
	}
	if !req.IsProxyCache {
		if err := k.authorizeAssetMutation(ctx, req.Repository, req.RelPath, req.Coordinate); err != nil {
			return domain.Asset{}, err
		}
	}
	bs, err := k.blobStoreForPool(ctx, req.Repository.PoolID)
	if err != nil {
		return domain.Asset{}, err
	}
	blob, err := k.putAssetBlob(ctx, bs, req)
	if err != nil {
		return domain.Asset{}, err
	}

	if req.IsProxyCache {
		if err := k.authorizeProxyPath(ctx, req.Repository, req.RelPath); err != nil {
			return domain.Asset{}, err
		}
	}

	// A reused generation can be reclaimed before the new reference is written.
	// Verify the physical address before creating a reference;
	// if GC claims this row after the check, the asset's FK rejects the stale ID.
	exists, err := bs.Exists(ctx, blob.ObjectKey())
	if err != nil {
		return domain.Asset{}, domain.StorageError("verify published blob bytes", err)
	}
	if !exists {
		return domain.Asset{}, domain.Conflict("blob changed during publication, retry the upload")
	}

	if auth.AssetOriginFrom(ctx) == "migration" || req.IsProxyCache {
		return k.recordAsset(ctx, req, blob)
	}
	var saved domain.Asset
	err = k.runPublication(ctx, req.Repository.ID, true, func(ctx context.Context) error {
		var err error
		saved, err = k.recordAsset(ctx, req, blob)
		return err
	})
	return saved, err
}
func (k *Kernel) putAssetBlob(ctx context.Context, bs spi.BlobStore, req spi.PutAssetRequest) (domain.Blob, error) {
	blobForDigest := func(d spi.BlobDigest) (domain.Blob, error) {
		if req.ExpectedSHA256 != "" && !strings.EqualFold(req.ExpectedSHA256, d.SHA256) {
			return domain.Blob{}, domain.ChecksumMismatch(fmt.Sprintf("sha256 mismatch: expected %s, got %s", req.ExpectedSHA256, d.SHA256))
		}
		if req.ExpectedSHA1 != "" && !strings.EqualFold(req.ExpectedSHA1, d.SHA1) {
			return domain.Blob{}, domain.ChecksumMismatch(fmt.Sprintf("sha1 mismatch: expected %s, got %s", req.ExpectedSHA1, d.SHA1))
		}
		if req.ExpectedMD5 != "" && !strings.EqualFold(req.ExpectedMD5, d.MD5) {
			return domain.Blob{}, domain.ChecksumMismatch(fmt.Sprintf("md5 mismatch: expected %s, got %s", req.ExpectedMD5, d.MD5))
		}
		return domain.Blob{ID: domain.NewBlobID(), PoolID: req.Repository.PoolID, SHA256: d.SHA256, SHA512: d.SHA512, SHA1: d.SHA1, MD5: d.MD5, SizeBytes: d.SizeBytes}, nil
	}
	writer, managed := k.store.(spi.BlobWriteStore)
	if !managed {
		digest, err := bs.Put(ctx, req.Body)
		if err != nil {
			return domain.Blob{}, putBlobError(err)
		}
		blob, err := blobForDigest(digest)
		if err != nil {
			return domain.Blob{}, err
		}
		return k.store.UpsertBlob(ctx, blob)
	}
	keyed, ok := bs.(spi.KeyedBlobStore)
	if !ok {
		return domain.Blob{}, domain.InvalidState("blob storage does not support immutable object keys")
	}
	limited, stopLimit := context.WithTimeout(ctx, spi.BlobWriteMaxDuration)
	defer stopLimit()
	writeCtx, stopWrite := context.WithCancelCause(limited)
	defer stopWrite(nil)
	stopShutdown := context.AfterFunc(k.bgCtx, func() { stopWrite(context.Canceled) })
	defer stopShutdown()
	leaseCtx, stopLease := context.WithCancel(writeCtx)
	var heartbeatDone <-chan struct{}
	finishLease := func() {
		stopLease()
		if heartbeatDone != nil {
			<-heartbeatDone
		}
	}
	defer finishLease()

	var blob domain.Blob
	var missing *domain.Blob
	var fresh bool
	_, err := keyed.PutWithKey(writeCtx, req.Body, func(digest spi.BlobDigest) (string, error) {
		candidate, err := blobForDigest(digest)
		if err != nil {
			return "", err
		}
		candidate.StorageKey = candidate.SHA256 + strings.ReplaceAll(candidate.ID.String(), "-", "")
		blob, err = writer.PrepareBlobWrite(writeCtx, candidate, nil)
		if err != nil {
			return "", err
		}
		if blob.ID != candidate.ID {
			exists, err := bs.Exists(writeCtx, blob.ObjectKey())
			if err != nil {
				return "", domain.StorageError("verify existing blob bytes", err)
			}
			if exists {
				return "", nil
			}
			observed := blob
			missing = &observed
			blob, err = writer.PrepareBlobWrite(writeCtx, candidate, missing)
			if err != nil || blob.ID != candidate.ID {
				return "", err
			}
		}
		k.bgMu.Lock()
		defer k.bgMu.Unlock()
		if err := k.bgCtx.Err(); err != nil {
			return "", err
		}
		fresh = true
		done := make(chan struct{})
		heartbeatDone = done
		k.bgWG.Go(func() {
			defer close(done)
			ticker := time.NewTicker(k.blobWriteRenewInterval)
			defer ticker.Stop()
			if err := renewBlobWriteLease(leaseCtx, writer, candidate.ID, ticker.C); err != nil && leaseCtx.Err() == nil {
				stopWrite(err)
			}
		})
		return candidate.StorageKey, nil
	})
	// Once storage returns, the registration transaction owns the lease check.
	// Stop the heartbeat before it can mistake a committed intent for a lost lease.
	finishLease()
	if err != nil {
		// A storage error after handing off the key may still have committed bytes.
		// The inactive lease and quiet interval let GC resolve that outcome.
		if cause := context.Cause(writeCtx); cause != nil {
			return domain.Blob{}, putBlobError(cause)
		}
		return domain.Blob{}, putBlobError(err)
	}
	if !fresh {
		return blob, nil
	}
	saved, err := writer.CommitBlobWrite(writeCtx, blob, missing)
	if err != nil {
		// Storage confirmed the PUT. Release its lease even if registration failed.
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_ = writer.ConfirmUnpublishedBlobWrite(cleanup, blob.ID)
	}
	return saved, err
}

func renewBlobWriteLease(ctx context.Context, writer spi.BlobWriteStore, id domain.BlobID, ticks <-chan time.Time) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticks:
			renewCtx, cancel := context.WithTimeout(ctx, spi.BlobWriteLease/3)
			err := writer.RenewBlobWriteLease(renewCtx, id)
			cancel()
			if err != nil {
				return err
			}
		}
	}
}

func putBlobError(err error) error {
	if de, ok := domain.AsError(err); ok {
		return de
	}
	return domain.StorageError("store blob bytes", err)
}

func (k *Kernel) recordAsset(ctx context.Context, req spi.PutAssetRequest, blob domain.Blob) (domain.Asset, error) {
	var err error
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
		now := k.proxyCache.now()
		cachedAt = &now
	}

	principal := auth.PrincipalFrom(ctx)
	origin, uploader := auth.AssetOriginFrom(ctx), principal.Username
	if req.IsProxyCache {
		origin = "proxy_cache"
	} else if origin == "" {
		origin = "upload"
	}
	if uploader == "" || !principal.Authenticated && uploader == domain.AnonymousPrincipal().Username {
		switch origin {
		case "proxy_cache":
			uploader = "proxy"
		case "migration":
			uploader = "migration"
		default:
			uploader = "anonymous"
		}
	}

	asset := domain.Asset{
		ID:           domain.NewAssetID(),
		RepoID:       req.Repository.ID,
		ArtifactID:   artifactID,
		BlobID:       blob.ID,
		StorageKey:   blob.StorageKey,
		Path:         req.RelPath,
		ContentType:  contentType,
		SizeBytes:    blob.SizeBytes,
		SHA256:       blob.SHA256,
		SHA512:       blob.SHA512,
		Uploader:     uploader,
		UploaderIP:   auth.ClientIPFrom(ctx),
		Origin:       origin,
		SHA1:         blob.SHA1,
		MD5:          blob.MD5,
		UpstreamETag: req.UpstreamETag,
		CachedAt:     cachedAt,
	}
	if req.IsProxyCache {
		asset.UpstreamSourceURLHash, _ = ctx.Value(proxySourceURLHashKey{}).(string)
	}
	if store, ok := k.store.(spi.QuotaAwareArtifactStore); ok {
		var saved domain.Asset
		var projected int64
		if writer, ok := store.(interface {
			WriteAsset(context.Context, domain.Asset, bool) (domain.Asset, int64, error)
		}); ok {
			var mutable bool
			if k.formats != nil {
				if driver, found := k.formats.Get(req.Repository.Format); found {
					if classifier, ok := driver.(interface{ AllowsOverwrite(string) bool }); ok {
						mutable = classifier.AllowsOverwrite(req.RelPath)
					}
				}
			}
			saved, projected, err = writer.WriteAsset(ctx, asset, mutable)
		} else if req.Repository.WritePolicy == domain.WriteOnce {
			return domain.Asset{}, domain.InvalidState("atomic write policy enforcement unavailable")
		} else {
			saved, projected, err = store.UpsertAssetWithQuota(ctx, asset, req.Repository.QuotaBytes)
		}
		detail := quotaAuditDetail{ProjectedBytes: projected, QuotaBytes: req.Repository.QuotaBytes}
		actor := auth.PrincipalFrom(ctx)
		if domain.IsCode(err, domain.ErrCodeQuotaExceeded) {
			afterPublication(ctx, false, func(ctx context.Context) {
				k.emit(ctx, actor, "repository.quota.exceeded", "repository", asset.RepoID.String(), "rejected", detail)
			})
		}
		if err == nil && detail.QuotaBytes > 0 &&
			100*float64(projected)/float64(detail.QuotaBytes) >= float64(quotaWarnPercent(req.Repository.QuotaWarnPercent)) {
			afterPublication(ctx, true, func(ctx context.Context) {
				k.emit(ctx, actor, "repository.quota.warning", "repository", asset.RepoID.String(), "warning", detail)
			})
		}
		if err == nil {
			k.publishAsset(ctx, req, saved)
		}
		return saved, err
	}
	if req.Repository.WritePolicy == domain.WriteOnce {
		return domain.Asset{}, domain.InvalidState("atomic write policy enforcement unavailable")
	}
	if req.Repository.QuotaBytes > 0 {
		return domain.Asset{}, domain.Internal("atomic quota enforcement is unavailable", nil)
	}
	saved, err := k.store.UpsertAsset(ctx, asset)
	if err == nil {
		k.publishAsset(ctx, req, saved)
	}
	return saved, err
}

func (k *Kernel) publishAsset(ctx context.Context, req spi.PutAssetRequest, asset domain.Asset) {
	afterPublication(ctx, true, func(ctx context.Context) { k.assetCommitted(ctx, req, asset) })
}
func (k *Kernel) assetCommitted(ctx context.Context, req spi.PutAssetRequest, asset domain.Asset) {
	updateMigrationInventory(ctx, asset.RepoID, asset.Path, &asset)
	k.emit(ctx, auth.PrincipalFrom(ctx), "asset.published", "asset", asset.ID.String(), "success", spi.AssetPublishedDetail{
		RepoID: asset.RepoID, AssetID: asset.ID, Path: asset.Path, SHA256: asset.SHA256, Format: req.Repository.Format, IsProxyCache: req.IsProxyCache,
	})
}

func (k *Kernel) SignClearsign(ctx context.Context, repo domain.Repository, data []byte) ([]byte, bool, error) {
	if k.metadataSigner == nil {
		return nil, false, nil
	}
	return k.metadataSigner.SignClearsign(ctx, repo, data)
}

func (k *Kernel) SignDetachedASCII(ctx context.Context, repo domain.Repository, data []byte) ([]byte, bool, error) {
	if k.metadataSigner == nil {
		return nil, false, nil
	}
	return k.metadataSigner.SignDetachedASCII(ctx, repo, data)
}

func (k *Kernel) PublicKeyArmored(ctx context.Context, repo domain.Repository) ([]byte, bool, error) {
	if k.metadataSigner == nil {
		return nil, false, nil
	}
	return k.metadataSigner.PublicKeyArmored(ctx, repo)
}

// CheckDownload implements spi.DownloadGuard for metadata-only protocol responses.
func (k *Kernel) CheckDownload(ctx context.Context, repo domain.Repository, asset domain.Asset) error {
	if k.downloadGuard != nil {
		return k.downloadGuard.CheckDownload(ctx, repo, asset)
	}
	return nil
}

func (k *Kernel) GetDownloadAsset(ctx context.Context, repo domain.Repository, relPath string) (domain.Asset, io.ReadCloser, error) {
	return k.getAsset(ctx, repo, relPath, k.downloadGuard)
}

func (k *Kernel) GetAsset(ctx context.Context, repo domain.Repository, relPath string) (domain.Asset, io.ReadCloser, error) {
	guard := k.downloadGuard
	if spi.IsInternalAssetRead(ctx) {
		guard = nil
	}
	return k.getAsset(ctx, repo, relPath, guard)
}

func (k *Kernel) getAsset(ctx context.Context, repo domain.Repository, relPath string, guard spi.DownloadGuard) (domain.Asset, io.ReadCloser, error) {
	asset, err := k.HeadAsset(ctx, repo, relPath)
	if err != nil {
		return domain.Asset{}, nil, err
	}
	if guard != nil {
		if err := guard.CheckDownload(ctx, repo, asset); err != nil {
			return domain.Asset{}, nil, err
		}
	}
	bs, err := k.blobStoreForPool(ctx, repo.PoolID)
	if err != nil {
		return domain.Asset{}, nil, err
	}
	rc, err := bs.Open(ctx, asset.ObjectKey())
	if err != nil {
		return domain.Asset{}, nil, domain.StorageError("open blob stream", err)
	}
	return asset, rc, nil
}

func (k *Kernel) HeadAsset(ctx context.Context, repo domain.Repository, relPath string) (domain.Asset, error) {
	if err := k.authorizeProxyPath(ctx, repo, relPath); err != nil {
		return domain.Asset{}, err
	}
	if err := k.authorizeProtocolRead(ctx, repo, relPath, nil); err != nil {
		return domain.Asset{}, err
	}
	return k.store.GetAssetByPath(ctx, repo.ID, relPath)
}

// GetAssetArtifact reads the catalog identity linked by an asset snapshot.
func (k *Kernel) GetAssetArtifact(ctx context.Context, repo domain.Repository, asset domain.Asset) (domain.Artifact, error) {
	if asset.RepoID != repo.ID || asset.ArtifactID == nil {
		return domain.Artifact{}, domain.NotFound("asset artifact not found")
	}
	if err := k.authorizeProxyPath(ctx, repo, asset.Path); err != nil {
		return domain.Artifact{}, err
	}
	if err := k.auth.AuthorizeRepositoryScope(ctx, auth.PrincipalFrom(ctx), repo, domain.PermRead, k.AssetScope(repo, asset.Path, nil)); err != nil {
		return domain.Artifact{}, err
	}
	return k.store.GetArtifactByID(ctx, repo.ID, *asset.ArtifactID)
}

func (k *Kernel) DeleteAsset(ctx context.Context, repo domain.Repository, relPath string) error {
	if err := k.authorizeAssetMutation(ctx, repo, relPath, nil); err != nil {
		return err
	}
	err := k.store.DeleteAssetByPath(ctx, repo.ID, relPath)
	if err == nil {
		updateMigrationInventory(ctx, repo.ID, relPath, nil)
	}
	return err
}

func (k *Kernel) ListAssets(ctx context.Context, repoID domain.RepoID, prefix string, limit int) ([]domain.Asset, error) {
	if limit <= 0 {
		limit = 50
	}
	var allowed func(domain.Asset) bool
	if auth.HasResourceScope(ctx) {
		repo, err := k.store.GetRepository(ctx, repoID)
		if err != nil {
			return nil, err
		}
		check, err := k.auth.RepositoryAccess(ctx, auth.PrincipalFrom(ctx), repo, domain.PermRead)
		if err != nil {
			return nil, err
		}
		if !check(auth.ResourceScope{RepoDiscoveryOnly: true}) {
			return nil, domain.Forbidden("insufficient repository permission")
		}
		if !check(auth.ResourceScope{}) {
			allowed = func(a domain.Asset) bool { return check(k.AssetScope(repo, a.Path, nil)) }
		}
	}
	var items []domain.Asset
	err := k.walkAssetPages(ctx, repoID, prefix, min(limit, 256), func(a domain.Asset) (bool, error) {
		if allowed == nil || allowed(a) {
			items = append(items, a)
		}
		return len(items) < limit, nil
	})
	return items, err
}

func (k *Kernel) FetchUpstream(ctx context.Context, repo domain.Repository, relPath string) (*spi.UpstreamResponse, error) {
	return k.FetchUpstreamWithOptions(ctx, repo, relPath, spi.UpstreamFetchOptions{})
}

func (k *Kernel) FetchUpstreamWithOptions(ctx context.Context, repo domain.Repository, relPath string, opts spi.UpstreamFetchOptions) (*spi.UpstreamResponse, error) {
	resource := opts.ResourcePath
	if resource == "" {
		resource = relPath
	}
	if opts.Discovery {
		switch opts.Method {
		case "", http.MethodGet, http.MethodHead:
		default:
			return nil, domain.InvalidInput("proxy discovery requires a read method")
		}
		scope := auth.ResourceScope{RepoDiscoveryOnly: true}
		if err := k.auth.AuthorizeRepositoryScope(ctx, auth.PrincipalFrom(ctx), repo, domain.PermRead, scope); err != nil {
			return nil, err
		}
	} else if err := k.authorizeProtocolRead(ctx, repo, resource, nil); err != nil {
		return nil, err
	}
	return k.fetchUpstream(ctx, repo, relPath, opts)
}

func (k *Kernel) fetchUpstream(ctx context.Context, repo domain.Repository, relPath string, opts spi.UpstreamFetchOptions) (*spi.UpstreamResponse, error) {
	resource := opts.ResourcePath
	if resource == "" {
		resource = relPath
	}
	if err := k.authorizeProxyPath(ctx, repo, resource); err != nil {
		return nil, err
	}
	if repo.Upstream == nil || repo.Upstream.URL == "" {
		return nil, domain.InvalidState("proxy repository has no upstream url configured")
	}
	ctx, end := k.tracer.StartSpan(ctx, "proxy.upstream_fetch",
		observability.SpanAttr{Key: "repo.name", Value: repo.Name},
		observability.SpanAttr{Key: "repo.format", Value: repo.Format},
	)
	var spanErr error
	defer func() { end(spanErr) }()

	targetURL := proxyUpstreamURL(repo.Upstream.URL, relPath)
	client := k.httpClient
	credentials := true
	if opts.Reference != "" {
		var referenceErr error
		targetURL, client, credentials, referenceErr = referenceUpstream(client, targetURL, opts.Reference)
		if referenceErr != nil {
			spanErr = referenceErr
			return nil, spanErr
		}
	}
	client, err := k.outboundProxies.clientForRepository(client, repo, !credentials)
	if err != nil {
		spanErr = err
		return nil, err
	}
	if validator, ok := ctx.Value(proxyValidatorKey{}).(*proxyValidator); ok {
		checkRedirect := client.CheckRedirect
		client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			if req.URL.String() != validator.url {
				req.Header.Del("If-None-Match")
			}
			return checkRedirect(req, via)
		}
	}
	req, err := http.NewRequestWithContext(ctx, opts.Method, targetURL, opts.Body)
	if err != nil {
		spanErr = domain.UpstreamError("build upstream request", err)
		return nil, spanErr
	}
	for key, values := range opts.Headers {
		if !strings.EqualFold(key, "Proxy-Authorization") {
			req.Header[key] = append([]string(nil), values...)
		}
	}
	if opts.IfNoneMatch != "" {
		req.Header.Set("If-None-Match", opts.IfNoneMatch)
	}
	if tp := observability.TraceparentFrom(ctx); tp != "" {
		req.Header.Set("Traceparent", tp)
	}
	if credentials && req.Header.Get("Authorization") == "" && repo.Upstream.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+repo.Upstream.BearerToken)
	} else if credentials && req.Header.Get("Authorization") == "" && repo.Upstream.Username != "" {
		req.SetBasicAuth(repo.Upstream.Username, repo.Upstream.Password)
	}
	client.Transport = &proxyIdleTransport{base: client.Transport, timeout: k.proxyCache.readIdleTimeout}
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		k.metrics.ObserveProxyUpstream(repo.Format, 599, time.Since(start))
		spanErr = domain.UpstreamError("upstream request failed", err)
		return nil, spanErr
	}
	k.metrics.ObserveProxyUpstream(repo.Format, resp.StatusCode, time.Since(start))
	return &spi.UpstreamResponse{
		StatusCode:    resp.StatusCode,
		Header:        resp.Header.Clone(),
		URL:           resp.Request.URL.String(),
		ContentType:   resp.Header.Get("Content-Type"),
		ContentLength: resp.ContentLength,
		ETag:          resp.Header.Get("ETag"),
		Body:          resp.Body,
	}, nil
}

func (k *Kernel) Authorize(ctx context.Context, principal domain.Principal, repo domain.Repository, perm domain.Permission) error {
	if err := k.auth.AuthorizeRepository(ctx, principal, repo, perm); err != nil {
		return err
	}
	if scope := auth.ResourceScopeFrom(ctx); perm == domain.PermRead && scope.Path != "" && !scope.RepoDiscoveryOnly {
		return k.authorizeProxyPath(ctx, repo, scope.Path)
	}
	if perm == domain.PermWrite {
		return repo.CheckWrite()
	}
	return nil
}

func (k *Kernel) PublishEvent(ctx context.Context, ev spi.Event) {
	k.events.Publish(ctx, ev)
}
