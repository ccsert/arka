package core

import (
	"context"
	"encoding/json"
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
	prepared, err := k.PrepareAsset(ctx, req)
	if err != nil {
		return domain.Asset{}, err
	}
	return prepared(ctx)
}

type reindexRepositoryKey struct{}

func (k *Kernel) PutReindexMetadata(ctx context.Context, req spi.PutAssetRequest) (domain.Asset, error) {
	repo, ok := ctx.Value(reindexRepositoryKey{}).(domain.Repository)
	if !ok || repo.ID != req.Repository.ID || repo.Type != domain.RepoTypeHosted || req.IsProxyCache || req.Coordinate != nil {
		return domain.Asset{}, domain.InvalidState("generated metadata requires an active hosted repository reindex")
	}
	driver, ok := k.formats.Get(repo.Format)
	if !ok {
		return domain.Asset{}, domain.UnsupportedFormat(repo.Format)
	}
	classifier, ok := driver.(interface{ AllowsOverwrite(string) bool })
	if !ok || !classifier.AllowsOverwrite(req.RelPath) {
		return domain.Asset{}, domain.InvalidInput("path is not mutable repository metadata")
	}
	if _, ok := k.store.(spi.ReindexMetadataStore); !ok {
		return domain.Asset{}, domain.InvalidState("generated metadata storage is unavailable")
	}
	req.Repository = repo
	prepared, err := k.prepareAsset(ctx, req, true)
	if err != nil {
		return domain.Asset{}, err
	}
	return prepared(ctx)
}

func (k *Kernel) recordAsset(ctx context.Context, req spi.PutAssetRequest, blob domain.Blob, reindexMetadata bool) (domain.Asset, error) {
	var err error
	var artifactID *domain.ArtifactID
	var role string
	var variant []byte
	if req.Coordinate != nil && req.Coordinate.Name != "" {
		namespace := req.Coordinate.Namespace
		if req.Coordinate.CatalogNamespace != "" {
			namespace = req.Coordinate.CatalogNamespace
		}
		role, variant = string(req.Coordinate.RoleOverride), req.Coordinate.VariantAttributes
		art, err := k.store.UpsertArtifact(ctx, domain.Artifact{
			ID:         domain.NewArtifactID(),
			RepoID:     req.Repository.ID,
			Namespace:  namespace,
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
		RoleOverride: role, VariantAttributes: string(variant),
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
		if reindexMetadata {
			writer, ok := store.(spi.ReindexMetadataStore)
			if !ok {
				return domain.Asset{}, domain.InvalidState("generated metadata storage is unavailable")
			}
			saved, projected, err = writer.WriteReindexMetadata(ctx, asset)
		} else if writer, ok := store.(interface {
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
				k.emit(ctx, actor, "repository.quota.exceeded", "repository", asset.RepoID.String(), "rejected", detail, req.Repository)
			})
		}
		if err == nil && detail.QuotaBytes > 0 &&
			100*float64(projected)/float64(detail.QuotaBytes) >= float64(quotaWarnPercent(req.Repository.QuotaWarnPercent)) {
			afterPublication(ctx, true, func(ctx context.Context) {
				k.emit(ctx, actor, "repository.quota.warning", "repository", asset.RepoID.String(), "warning", detail, req.Repository)
			})
		}
		if err == nil {
			err = k.publishAsset(ctx, req, saved)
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
		err = k.publishAsset(ctx, req, saved)
	}
	return saved, err
}

func (k *Kernel) publishAsset(ctx context.Context, req spi.PutAssetRequest, asset domain.Asset) error {
	detail, err := json.Marshal(spi.AssetPublishedDetail{
		RepoID: asset.RepoID, AssetID: asset.ID, Path: asset.Path, SHA256: asset.SHA256, Format: req.Repository.Format, IsProxyCache: req.IsProxyCache,
	})
	if err != nil {
		return err
	}
	ev := (spi.Event{
		ID: spi.NewWebhookEventID(), Action: "asset.published", Actor: auth.PrincipalFrom(ctx).Username,
		ResourceType: "asset", ResourceID: asset.ID.String(), Outcome: "success", RequestID: auth.RequestIDFrom(ctx),
		Detail: detail, OccurredAt: time.Now().UTC(),
	}).WithRepository(req.Repository)
	if err := k.enqueuePublicationWebhook(ctx, &ev); err != nil {
		return err
	}
	afterPublication(ctx, true, func(ctx context.Context) {
		updateMigrationInventory(ctx, asset.RepoID, asset.Path, &asset)
		if k.events != nil {
			k.events.Publish(ctx, ev)
		}
	})
	return nil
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

// PrepareListingContext snapshots effective RBAC grants across the listing repositories
// and their group ancestors so large protocol listings avoid per-asset grant queries.
func (k *Kernel) PrepareListingContext(ctx context.Context, actor domain.Principal, repos []domain.Repository) (context.Context, error) {
	if len(repos) == 0 {
		return ctx, nil
	}
	seen := make(map[domain.RepoID]struct{}, len(repos))
	all := make([]domain.Repository, 0, len(repos))
	add := func(r domain.Repository) {
		if r.ID.IsZero() {
			return
		}
		if _, ok := seen[r.ID]; ok {
			return
		}
		seen[r.ID] = struct{}{}
		all = append(all, r)
	}
	for _, r := range repos {
		add(r)
		for _, ancestor := range r.GroupAncestors {
			add(ancestor)
		}
	}
	return k.directoryContext(ctx, actor, all)
}

// GetAssetArtifacts batch-resolves catalog coordinates for authorized assets in a repository.
func (k *Kernel) GetAssetArtifacts(ctx context.Context, repo domain.Repository, assets []domain.Asset) (map[domain.AssetID]domain.Artifact, error) {
	if len(assets) == 0 {
		return nil, nil
	}
	check, err := k.auth.RepositoryAccess(ctx, auth.PrincipalFrom(ctx), repo, domain.PermRead)
	if err != nil {
		if domain.IsCode(err, domain.ErrCodeForbidden) || domain.IsCode(err, domain.ErrCodeUnauthorized) {
			return nil, nil
		}
		return nil, err
	}
	if !check(auth.ResourceScope{RepoDiscoveryOnly: true}) {
		return nil, nil
	}
	var proxyCheck func(context.Context, string) error
	if repo.Type == domain.RepoTypeProxy {
		proxyCheck, err = k.proxyPathCheck(ctx, repo.ID)
		if err != nil {
			return nil, err
		}
	}
	fullAccess := check(auth.ResourceScope{})
	authorized := make([]domain.Asset, 0, len(assets))
	seenIDs := make(map[domain.ArtifactID]struct{})
	ids := make([]domain.ArtifactID, 0)
	for _, a := range assets {
		if a.RepoID != repo.ID || a.ArtifactID == nil {
			continue
		}
		if proxyCheck != nil {
			if err := proxyCheck(ctx, k.canonicalProxyPath(ctx, repo, a.Path)); err != nil {
				if domain.IsCode(err, domain.ErrCodeForbidden) {
					continue
				}
				return nil, err
			}
		}
		if !fullAccess && !check(k.AssetScope(repo, a.Path, nil)) {
			continue
		}
		authorized = append(authorized, a)
		if _, ok := seenIDs[*a.ArtifactID]; !ok {
			seenIDs[*a.ArtifactID] = struct{}{}
			ids = append(ids, *a.ArtifactID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	byArtifact := make(map[domain.ArtifactID]domain.Artifact, len(ids))
	if batch, ok := k.store.(interface {
		TreeCoordinates(context.Context, domain.RepoID, []domain.ArtifactID) (map[domain.ArtifactID]domain.Artifact, error)
	}); ok {
		const chunkSize = 500
		for start := 0; start < len(ids); start += chunkSize {
			part, err := batch.TreeCoordinates(ctx, repo.ID, ids[start:min(start+chunkSize, len(ids))])
			if err != nil {
				return nil, err
			}
			for id, art := range part {
				byArtifact[id] = art
			}
		}
	} else {
		for _, id := range ids {
			art, err := k.store.GetArtifactByID(ctx, repo.ID, id)
			if domain.IsCode(err, domain.ErrCodeNotFound) {
				continue
			}
			if err != nil {
				return nil, err
			}
			byArtifact[id] = art
		}
	}
	out := make(map[domain.AssetID]domain.Artifact, len(authorized))
	for _, a := range authorized {
		if art, ok := byArtifact[*a.ArtifactID]; ok {
			out[a.ID] = art
		}
	}
	return out, nil
}

func (k *Kernel) DeleteAsset(ctx context.Context, repo domain.Repository, relPath string) error {
	if err := k.authorizeAssetMutation(ctx, repo, relPath, nil); err != nil {
		return err
	}
	return k.runPublication(ctx, repo.ID, true, func(ctx context.Context) error {
		if err := k.store.DeleteAssetByPath(ctx, repo.ID, relPath); err != nil {
			return err
		}
		ev := (spi.Event{
			Action: "asset.deleted", Actor: auth.PrincipalFrom(ctx).Username,
			ResourceType: "asset", ResourceID: relPath, Outcome: "success",
		}).WithRepository(repo)
		detail := struct {
			Path string `json:"path"`
		}{relPath}
		if err := k.persistAuditedEvent(ctx, ev, ev.Action, detail); err != nil {
			return err
		}
		afterPublication(ctx, true, func(ctx context.Context) {
			updateMigrationInventory(ctx, repo.ID, relPath, nil)
		})
		return nil
	})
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
	if ctx.Value(diagnosticProbeKey{}) == nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		event := proxyObservation(start, status, err)
		k.proxyCache.diagnostics.record(repo.ID, "", &event)
	}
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
