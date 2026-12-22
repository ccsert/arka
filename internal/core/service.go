package core

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/observability"
	"github.com/ccsert/arka/internal/spi"
)

var validRepoNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

// Kernel is the format-agnostic micro-kernel orchestrating repositories, assets, auth, events, and migrations.
type Kernel struct {
	routingSnapshot     atomic.Pointer[routingSnapshot]
	metadataInventories spi.RevisionCache[spi.MetadataInventory]
	metadataMembers     spi.RevisionCache[[]spi.MetadataMember]
	metadataLookups     spi.RevisionCache[domain.Asset]
	store               spi.Store
	formats             *spi.FormatRegistry
	blobStores          *spi.BlobStoreRegistry
	migrationDrivers    *spi.MigrationSourceRegistry
	auth                *auth.Service
	events              spi.EventBus
	httpClient          *http.Client
	outboundProxies     outboundProxyPool
	baseURL             string
	defaultPoolID       domain.PoolID
	metrics             *observability.Metrics
	tracer              *observability.Tracer
	presign             PresignConfig
	proxyCache          *proxyCacheManager
	jobEnqueuer         spi.AsyncJobEnqueuer
	downloadGuard       spi.DownloadGuard
	metadataSigner      spi.MetadataSigner

	migrationCopyInventory *MigrationCopyInventory

	poolMu    sync.RWMutex
	poolCache map[domain.PoolID]cachedBlobStore
	poolOps   sync.Mutex

	blobWriteRenewInterval time.Duration
	bgMu                   sync.Mutex
	bgWG                   sync.WaitGroup
	bgCtx                  context.Context
	bgCancel               context.CancelFunc
}

type KernelOptions struct {
	UpstreamHTTPClient *http.Client
	Store              spi.Store
	Formats            *spi.FormatRegistry
	BlobStores         *spi.BlobStoreRegistry
	MigrationDrivers   *spi.MigrationSourceRegistry
	Auth               *auth.Service
	Events             spi.EventBus
	BaseURL            string
	DefaultPoolID      domain.PoolID
	DefaultBlobStore   spi.BlobStore
	Metrics            *observability.Metrics
	Tracer             *observability.Tracer
	Presign            PresignConfig
	JobEnqueuer        spi.AsyncJobEnqueuer
	DownloadGuard      spi.DownloadGuard
	MetadataSigner     spi.MetadataSigner

	MigrationCopyInventory *MigrationCopyInventory
	// BlobWriteRenewInterval can shorten the default renewal interval.
	BlobWriteRenewInterval time.Duration
}

func NewKernel(opts KernelOptions) *Kernel {
	bgCtx, bgCancel := context.WithCancel(context.Background())
	metrics := opts.Metrics
	if metrics == nil {
		metrics = observability.NewMetrics()
	}
	httpClient := opts.UpstreamHTTPClient
	if httpClient == nil {
		httpClient = defaultUpstreamHTTPClient()
	}
	poolCache := make(map[domain.PoolID]cachedBlobStore)
	renewInterval := spi.BlobWriteLease / 3
	if opts.BlobWriteRenewInterval > 0 {
		renewInterval = min(renewInterval, opts.BlobWriteRenewInterval)
	}

	k := &Kernel{
		migrationCopyInventory: opts.MigrationCopyInventory,

		store:                  opts.Store,
		formats:                opts.Formats,
		blobStores:             opts.BlobStores,
		migrationDrivers:       opts.MigrationDrivers,
		auth:                   opts.Auth,
		events:                 opts.Events,
		httpClient:             httpClient,
		baseURL:                strings.TrimRight(opts.BaseURL, "/"),
		defaultPoolID:          opts.DefaultPoolID,
		metrics:                metrics,
		tracer:                 opts.Tracer,
		presign:                opts.Presign,
		proxyCache:             newProxyCacheManager(),
		jobEnqueuer:            opts.JobEnqueuer,
		downloadGuard:          opts.DownloadGuard,
		metadataSigner:         opts.MetadataSigner,
		poolCache:              poolCache,
		blobWriteRenewInterval: renewInterval,
		bgCtx:                  bgCtx,
		bgCancel:               bgCancel,
	}

	if k.downloadGuard != nil {
		k.downloadGuard = groupDownloadGuard{k.downloadGuard}
	}
	if store, ok := k.store.(policyChangeSource); ok {
		k.bgWG.Go(func() { k.watchPolicies(store) })
	}
	if !opts.DefaultPoolID.IsZero() && opts.DefaultBlobStore != nil {
		k.poolCache[opts.DefaultPoolID] = k.cacheBlobStore(opts.DefaultBlobStore, time.Time{})
	}
	if _, ok := k.store.(uploadStore); ok {
		k.bgWG.Go(k.cleanAbandonedUploads)
	}

	// Register live PostgreSQL storage gauge scraper for Prometheus /metrics.
	if k.store != nil {
		k.metrics.SetStorageScraper(func(ctx context.Context) (observability.StorageSnapshot, error) {
			ov, err := k.store.OverviewStats(ctx)
			if err != nil {
				return observability.StorageSnapshot{}, err
			}
			snap := observability.StorageSnapshot{
				Repositories: ov.Repositories,
				Artifacts:    ov.Artifacts,
				Assets:       ov.Assets,
				UniqueBlobs:  ov.UniqueBlobs,
				TotalBytes:   ov.TotalBytes,
			}
			if repos, err := k.store.ListRepositories(ctx, "", ""); err == nil {
				stats, err := k.batchRepositoryStats(ctx, repositoryIDs(repos))
				if err != nil {
					return snap, err
				}
				snap.RepoStats = make([]observability.RepoStorageMetric, 0, len(repos))
				for _, r := range repos {
					st := stats[r.ID]
					snap.RepoStats = append(snap.RepoStats, observability.RepoStorageMetric{
						Name:       r.Name,
						Format:     r.Format,
						Type:       string(r.Type),
						AssetCount: st.Assets,
						TotalBytes: st.TotalBytes,
					})
				}
			}
			return snap, nil
		})
	}

	// Wire audit recording & GC metrics cleanly via EventBus — zero cross-layer coupling.
	if k.events != nil {
		k.events.Subscribe(func(ctx context.Context, ev spi.Event) {
			if k.store != nil && !ev.AuditPersisted {
				if err := k.store.InsertAuditEvent(ctx, domain.AuditEvent{
					ID:           domain.NewAuditEventID(),
					Actor:        ev.Actor,
					Action:       ev.Action,
					ResourceType: ev.ResourceType,
					ResourceID:   ev.ResourceID,
					Outcome:      ev.Outcome,
					Detail:       ev.Detail,
					RequestID:    ev.RequestID,
					CreatedAt:    ev.OccurredAt,
				}); err != nil {
					slog.Warn("audit event persistence failed", "action", ev.Action, "resourceType", ev.ResourceType, "error", err)
				} else {
					auth.MarkRequestAudited(ctx)
				}
			}
			if ev.Action == "blob_gc.run" && len(ev.Detail) > 0 {
				var gcDetail struct {
					DryRun         bool  `json:"dryRun"`
					DeletedBlobs   int64 `json:"deletedBlobs"`
					ReclaimedBytes int64 `json:"reclaimedBytes"`
				}
				if json.Unmarshal(ev.Detail, &gcDetail) == nil && !gcDetail.DryRun {
					k.metrics.RecordBlobGC(gcDetail.DeletedBlobs, gcDetail.ReclaimedBytes)
				}
			}
		})
	}

	return k
}

// Shutdown cancels background jobs (e.g. running migrations) and waits cleanly before DB pools close.
func (k *Kernel) Shutdown(ctx context.Context) error {
	k.bgMu.Lock()
	k.bgCancel()
	k.bgMu.Unlock()
	k.outboundProxies.close()
	if err := ctx.Err(); err != nil {
		return err
	}
	done := make(chan struct{})
	go func() {
		k.bgWG.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (k *Kernel) Formats() *spi.FormatRegistry                   { return k.formats }
func (k *Kernel) MigrationDrivers() *spi.MigrationSourceRegistry { return k.migrationDrivers }
func (k *Kernel) Auth() *auth.Service                            { return k.auth }
func (k *Kernel) Store() spi.Store                               { return k.store }
func (k *Kernel) Events() spi.EventBus                           { return k.events }
func (k *Kernel) BaseURL() string                                { return k.baseURL }
func (k *Kernel) Metrics() *observability.Metrics                { return k.metrics }
func (k *Kernel) Tracer() *observability.Tracer                  { return k.tracer }
func (k *Kernel) PresignConfig() PresignConfig                   { return k.presign }

// RecheckAdmin resolves the current user, team roles and credential scope in
// the caller's transaction before an administrator-only mutation commits.
func (k *Kernel) RecheckAdmin(ctx context.Context, actor domain.Principal) error {
	if k.auth == nil {
		return domain.InvalidState("authentication unavailable")
	}
	if err := k.auth.RecheckAPIToken(ctx, actor); err != nil {
		return err
	}
	current, err := k.auth.RefreshPrincipal(ctx, actor)
	if err != nil {
		return err
	}
	return auth.RequireAdmin(current)
}

// ResolveBlobStore exposes pooled BlobStore lookup for retention/GC services.
func (k *Kernel) ResolveBlobStore(ctx context.Context, poolID domain.PoolID) (spi.BlobStore, error) {
	return k.blobStoreForPool(ctx, poolID)
}

// BootstrapAdmin seeds the initial administrator account if the users table is empty.
func (k *Kernel) BootstrapAdmin(ctx context.Context, username, password string) error {
	count, err := k.store.CountUsers(ctx)
	if err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return err
	}
	_, err = k.store.CreateUser(ctx, domain.User{
		ID:           domain.NewUserID(),
		Username:     username,
		DisplayName:  "Platform Administrator",
		Role:         domain.RoleAdmin,
		PasswordHash: hash,
	})
	return err
}

type CreateRepositoryInput struct {
	RoutingRuleID    *domain.RoutingRuleID
	ProxyPolicy      domain.ProxyPolicy
	WritePolicy      domain.WritePolicy
	ClearProxyAuth   bool
	Name             string
	Format           string
	Type             domain.RepoType
	PoolID           domain.PoolID
	Description      string
	AnonymousRead    bool
	Upstream         *domain.UpstreamConfig
	FormatConfig     json.RawMessage
	MemberIDs        []domain.RepoID
	QuotaBytes       int64
	QuotaWarnPercent int
}

func (k *Kernel) CreateRepository(ctx context.Context, actor domain.Principal, in CreateRepositoryInput) (domain.Repository, error) {
	if err := auth.RequireAdmin(actor); err != nil {
		return domain.Repository{}, err
	}
	in.WritePolicy = in.WritePolicy.Default()
	if !in.WritePolicy.Valid() {
		return domain.Repository{}, domain.InvalidInput("unknown write policy")
	}
	in.Name = strings.TrimSpace(in.Name)
	if !validRepoNameRe.MatchString(in.Name) {
		return domain.Repository{}, domain.InvalidInput("repository name must match ^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$")
	}
	driver, ok := k.formats.Get(in.Format)
	if !ok {
		return domain.Repository{}, domain.UnsupportedFormat(in.Format)
	}
	if !in.Type.Valid() {
		return domain.Repository{}, domain.InvalidInput("repository type must be hosted, proxy, or group")
	}
	caps := driver.Descriptor().Capabilities
	if (in.Type == domain.RepoTypeHosted && !caps.Hosted) ||
		(in.Type == domain.RepoTypeProxy && !caps.Proxy) ||
		(in.Type == domain.RepoTypeGroup && !caps.Group) {
		return domain.Repository{}, domain.InvalidInput(fmt.Sprintf("format %q does not support repository type %q", in.Format, in.Type))
	}
	if err := driver.ValidateConfig(in.FormatConfig); err != nil {
		return domain.Repository{}, domain.InvalidInput(err.Error())
	}

	if in.Upstream != nil {
		if in.Upstream.StreamingDownloadEnabled && in.Type != domain.RepoTypeProxy {
			return domain.Repository{}, domain.InvalidInput("streaming downloads require a proxy repository")
		}
		if err := prepareOutboundProxy(in.Upstream, in.ClearProxyAuth); err != nil {
			return domain.Repository{}, err
		}
	}
	if in.Type == domain.RepoTypeProxy {
		if in.Upstream == nil || strings.TrimSpace(in.Upstream.URL) == "" {
			return domain.Repository{}, domain.InvalidInput("proxy repository requires upstream.url")
		}
		if in.Upstream.CacheTTLSeconds <= 0 {
			in.Upstream.CacheTTLSeconds = 3600
		}
	}
	if err := validateProxyPolicy(in.Type, in.RoutingRuleID, in.ProxyPolicy); err != nil {
		return domain.Repository{}, err
	}
	if in.Type == domain.RepoTypeGroup {
		if err := k.validateGroupMembers(ctx, in.Format, domain.RepoID{}, in.MemberIDs); err != nil {
			return domain.Repository{}, err
		}
	}

	poolID := in.PoolID
	if poolID.IsZero() {
		var err error
		poolID, err = k.resolveDefaultPoolID(ctx)
		if err != nil {
			return domain.Repository{}, err
		}
	}

	if err := validateQuota(in.QuotaBytes, &in.QuotaWarnPercent); err != nil {
		return domain.Repository{}, err
	}
	repo, err := k.store.CreateRepository(ctx, domain.Repository{
		ID:            domain.NewRepoID(),
		RoutingRuleID: in.RoutingRuleID, ProxyPolicy: in.ProxyPolicy,
		Name:             in.Name,
		WritePolicy:      in.WritePolicy,
		Format:           in.Format,
		Type:             in.Type,
		PoolID:           poolID,
		Description:      in.Description,
		AnonymousRead:    in.AnonymousRead,
		Online:           true,
		Upstream:         in.Upstream,
		FormatConfig:     in.FormatConfig,
		MemberIDs:        in.MemberIDs,
		QuotaBytes:       in.QuotaBytes,
		QuotaWarnPercent: in.QuotaWarnPercent,
	})
	if err != nil {
		return domain.Repository{}, err
	}

	k.emit(ctx, actor, "repository.create", "repository", repo.ID.String(), "success", map[string]string{
		"name":   repo.Name,
		"format": repo.Format,
		"type":   string(repo.Type), "writePolicy": string(repo.WritePolicy),
	}, repo)
	return repo, nil
}

func (k *Kernel) validateGroupMembers(ctx context.Context, format string, selfID domain.RepoID, memberIDs []domain.RepoID) error {
	if len(memberIDs) > domain.MaxGroupEdges {
		return domain.InvalidInput("group edge budget exceeded")
	}
	seen := make(map[domain.RepoID]struct{}, len(memberIDs))
	for _, mid := range memberIDs {
		if !selfID.IsZero() && mid == selfID {
			return domain.InvalidInput("group repository cannot include itself")
		}
		if _, dup := seen[mid]; dup {
			return domain.InvalidInput("duplicate group member repository")
		}
		seen[mid] = struct{}{}
		member, err := k.store.GetRepository(ctx, mid)
		if err != nil {
			return domain.InvalidInput(fmt.Sprintf("group member %s not found", mid))
		}
		if member.Format != format {
			return domain.InvalidInput(fmt.Sprintf("group member %q format %q does not match group format %q", member.Name, member.Format, format))
		}
	}
	return nil
}

type UpdateRepositoryInput struct {
	StreamingDownloadEnabled *bool
	RoutingRuleID            *domain.RoutingRuleID // A zero ID clears the binding.
	ProxyPolicy              *domain.ProxyPolicyPatch
	WritePolicy              *string
	ClearProxyAuth           bool
	PreserveProxyURL         bool
	PreserveProxyUsername    bool
	ID                       domain.RepoID
	Description              *string
	AnonymousRead            *bool
	Online                   *bool
	Upstream                 *domain.UpstreamConfig
	FormatConfig             json.RawMessage
	FormatConfigPatch        json.RawMessage
	MemberIDs                []domain.RepoID
	QuotaBytes               *int64
	QuotaWarnPercent         *int
}

func (k *Kernel) UpdateRepository(ctx context.Context, actor domain.Principal, in UpdateRepositoryInput) (domain.Repository, error) {
	if err := k.RequireRepositoryAdmin(ctx, actor, in.ID); err != nil {
		return domain.Repository{}, err
	}
	existing, err := k.store.GetRepository(ctx, in.ID)
	if err != nil {
		return domain.Repository{}, err
	}
	if in.RoutingRuleID != nil {
		existing.RoutingRuleID = in.RoutingRuleID
		if in.RoutingRuleID.IsZero() {
			existing.RoutingRuleID = nil
		}
	}
	if in.ProxyPolicy != nil {
		in.ProxyPolicy.Apply(&existing.ProxyPolicy)
	}
	if err := validateProxyPolicy(existing.Type, existing.RoutingRuleID, existing.ProxyPolicy); err != nil {
		return domain.Repository{}, err
	}
	previousPolicy := existing.WritePolicy
	if in.WritePolicy != nil {
		existing.WritePolicy = domain.WritePolicy(*in.WritePolicy)
		if !existing.WritePolicy.Valid() {
			return domain.Repository{}, domain.InvalidInput("unknown write policy")
		}
	}
	if in.Description != nil {
		existing.Description = *in.Description
	}
	if in.AnonymousRead != nil {
		existing.AnonymousRead = *in.AnonymousRead
	}
	if in.Online != nil {
		existing.Online = *in.Online
	}
	if in.StreamingDownloadEnabled != nil && existing.Type != domain.RepoTypeProxy {
		return domain.Repository{}, domain.InvalidInput("streaming downloads require a proxy repository")
	}
	if in.Upstream != nil && existing.Type == domain.RepoTypeProxy {
		upstream, err := patchUpstream(existing.Upstream, in)
		if err != nil {
			return domain.Repository{}, err
		}
		existing.Upstream = upstream
	}
	if len(in.FormatConfigPatch) > 0 {
		in.FormatConfig, err = mergeFormatConfig(existing.FormatConfig, in.FormatConfigPatch)
		if err != nil {
			return domain.Repository{}, err
		}
	}
	if len(in.FormatConfig) > 0 {
		if driver, ok := k.formats.Get(existing.Format); ok {
			if err := driver.ValidateConfig(in.FormatConfig); err != nil {
				return domain.Repository{}, domain.InvalidInput(err.Error())
			}
		}
		existing.FormatConfig = in.FormatConfig
	}
	if in.MemberIDs != nil && existing.Type == domain.RepoTypeGroup {
		if err := k.validateGroupMembers(ctx, existing.Format, existing.ID, in.MemberIDs); err != nil {
			return domain.Repository{}, err
		}
	}
	existing.MemberIDs = in.MemberIDs

	if in.QuotaBytes != nil {
		existing.QuotaBytes = *in.QuotaBytes
	}
	if in.QuotaWarnPercent != nil {
		existing.QuotaWarnPercent = *in.QuotaWarnPercent
	}
	if err := validateQuota(existing.QuotaBytes, &existing.QuotaWarnPercent); err != nil {
		return domain.Repository{}, err
	}
	updated, err := k.store.UpdateRepository(ctx, existing)
	if err != nil {
		return domain.Repository{}, err
	}
	k.emit(ctx, actor, "repository.update", "repository", updated.ID.String(), "success", map[string]string{"name": updated.Name, "previousWritePolicy": string(previousPolicy), "writePolicy": string(updated.WritePolicy)}, updated)
	return updated, nil
}

func (k *Kernel) DeleteRepository(ctx context.Context, actor domain.Principal, id domain.RepoID) error {
	if err := auth.RequireAdmin(actor); err != nil {
		return err
	}
	repo, err := k.store.GetRepository(ctx, id)
	if err != nil {
		return err
	}
	if err := k.store.DeleteRepository(ctx, id); err != nil {
		return err
	}
	k.emit(ctx, actor, "repository.delete", "repository", id.String(), "success", nil, repo)
	return nil
}

func (k *Kernel) ListRepositories(ctx context.Context, actor domain.Principal, formatFilter, typeFilter string) ([]domain.Repository, error) {
	repos, _, err := k.repositoryDirectory(ctx, actor, formatFilter, typeFilter, false)
	return repos, err
}

func (k *Kernel) emit(ctx context.Context, actor domain.Principal, action, resourceType, resourceID, outcome string, detail any, repos ...domain.Repository) {
	if k.events == nil {
		return
	}
	var raw json.RawMessage
	if detail != nil {
		raw, _ = json.Marshal(detail)
	}
	ev := spi.Event{
		Action:       action,
		Actor:        actor.Username,
		ResourceType: resourceType,
		ResourceID:   resourceID,
		Outcome:      outcome,
		RequestID:    auth.RequestIDFrom(ctx),
		Detail:       raw,
		OccurredAt:   time.Now().UTC(),
	}
	if len(repos) != 0 {
		ev = ev.WithRepository(repos[0])
	}
	k.events.Publish(ctx, ev)
}
