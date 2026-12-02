package core

import (
	"context"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type PromoteBuildRequest struct {
	Source, Target                         domain.RepoID
	DryRun, CopyProperties, SkipPolicyGate bool
	Properties                             []domain.PropertyEntry
	Comment                                string
}

type PromotionBlock struct {
	Path    string
	Code    domain.ErrorCode
	Message string
}

type BuildPromotionResult struct {
	Status                      string
	PromotedPaths, SkippedPaths []string
	BlockedItems                []PromotionBlock
	Promotion                   *domain.BuildPromotion
}

type promotionCandidate struct {
	asset      domain.Asset
	properties []domain.PropertyEntry
}

type promotionPlan struct {
	source, target domain.Repository
	result         BuildPromotionResult
	candidates     []promotionCandidate
}

func (k *Kernel) PromoteBuild(ctx context.Context, actor domain.Principal, id domain.BuildID, req PromoteBuildRequest) (BuildPromotionResult, error) {
	store, err := k.buildStore(actor)
	if err != nil {
		return BuildPromotionResult{}, err
	}
	if req.Source.IsZero() || req.Target.IsZero() || req.Source == req.Target {
		return BuildPromotionResult{}, domain.InvalidInput("promotion requires distinct source and target repositories")
	}
	if req.SkipPolicyGate && auth.RequireAdmin(actor) != nil {
		return BuildPromotionResult{}, domain.Forbidden("admin role required to bypass promotion download policy")
	}
	if err := domain.ValidateProperties(req.Properties); err != nil {
		return BuildPromotionResult{}, err
	}
	ctx = auth.WithAssetOrigin(auth.WithPrincipal(ctx, actor), "build_promotion")
	var plan promotionPlan
	err = k.withReadSnapshot(ctx, func(ctx context.Context) error {
		var err error
		plan, err = k.planPromotion(ctx, store, actor, id, req, false)
		return err
	})
	if err != nil || req.DryRun {
		return plan.result, err
	}
	if len(plan.result.BlockedItems) != 0 {
		plan.result.PromotedPaths = []string{}
		return plan.result, nil
	}

	copied, err := k.copyPromotionBlobs(ctx, plan)
	if err != nil {
		return BuildPromotionResult{}, err
	}
	var result BuildPromotionResult
	err = withPublicationEvents(ctx, req.Target, func(ctx context.Context) error {
		return store.WithBuildWrite(ctx, []domain.RepoID{req.Source, req.Target}, req.Target, func(ctx context.Context) error {
			if err := k.auth.RecheckAPIToken(ctx, actor); err != nil {
				return err
			}
			plan, err := k.planPromotion(ctx, store, actor, id, req, true)
			if err != nil {
				return err
			}
			result = plan.result
			if len(result.BlockedItems) != 0 {
				result.PromotedPaths = []string{}
				return nil
			}
			return k.commitPromotion(ctx, store, actor, id, req, plan, copied, &result)
		})
	})
	return result, err
}

func (k *Kernel) planPromotion(ctx context.Context, store spi.BuildStore, actor domain.Principal, id domain.BuildID, req PromoteBuildRequest, lock bool) (promotionPlan, error) {
	plan := promotionPlan{result: BuildPromotionResult{
		Status: "planned", PromotedPaths: []string{}, SkippedPaths: []string{}, BlockedItems: []PromotionBlock{},
	}}
	var err error
	plan.source, err = k.store.GetRepository(ctx, req.Source)
	if err != nil {
		return plan, err
	}
	plan.target, err = k.store.GetRepository(ctx, req.Target)
	if err != nil {
		return plan, err
	}
	read, err := k.auth.RepositoryAccess(ctx, actor, plan.source, domain.PermRead)
	if err != nil {
		return plan, err
	}
	write, err := k.auth.RepositoryAccess(ctx, actor, plan.target, domain.PermWrite)
	if err != nil {
		return plan, err
	}
	if !read(auth.ResourceScope{RepoDiscoveryOnly: true}) || !write(auth.ResourceScope{DeferWriteToPutAsset: true}) {
		return plan, domain.Forbidden("insufficient promotion repository permission")
	}
	if plan.target.Type != domain.RepoTypeHosted || plan.target.Format != plan.source.Format {
		return plan, domain.InvalidInput("target must be hosted and use the same format as the source")
	}
	b, err := store.GetBuild(ctx, id, lock)
	if err != nil {
		return plan, err
	}
	var refs []domain.BuildArtifact
	for _, a := range b.Artifacts {
		if a.RepositoryID != req.Source {
			continue
		}
		if !read(k.AssetScope(plan.source, a.Path, nil)) || !write(k.AssetScope(plan.target, a.Path, nil)) {
			return plan, domain.Forbidden("insufficient permission on build promotion paths")
		}
		refs = append(refs, a)
	}
	if len(refs) == 0 {
		return plan, domain.NotFound("build has no produced assets in the source repository")
	}

	var guard spi.PromotionDownloadGuard
	if !req.SkipPolicyGate {
		download := k.downloadGuard
		if group, ok := download.(groupDownloadGuard); ok {
			download = group.DownloadGuard
		}
		guard, _ = download.(spi.PromotionDownloadGuard)
		if guard == nil {
			return plan, domain.InvalidState("promotion download policy is unavailable")
		}
	}
	_, used, err := k.store.RepositoryStats(ctx, req.Target)
	if err != nil {
		return plan, err
	}
	for _, ref := range refs {
		candidate, skip, err := k.checkPromotionCandidate(ctx, store, req, plan, ref, guard, used)
		if err != nil {
			problem, ok := domain.AsError(err)
			if !ok || problem.Status >= 500 && problem.Code != domain.ErrCodeQuotaExceeded {
				return plan, err
			}
			plan.result.Status = "blocked"
			plan.result.BlockedItems = append(plan.result.BlockedItems, PromotionBlock{ref.Path, problem.Code, problem.Message})
			continue
		}
		if skip {
			plan.result.SkippedPaths = append(plan.result.SkippedPaths, ref.Path)
			continue
		}
		if plan.target.QuotaBytes > 0 {
			used += candidate.asset.SizeBytes
		}
		plan.candidates = append(plan.candidates, candidate)
		plan.result.PromotedPaths = append(plan.result.PromotedPaths, ref.Path)
	}
	return plan, nil
}

func (k *Kernel) checkPromotionCandidate(ctx context.Context, store spi.BuildStore, req PromoteBuildRequest, plan promotionPlan, ref domain.BuildArtifact, guard spi.PromotionDownloadGuard, used int64) (promotionCandidate, bool, error) {
	var c promotionCandidate
	a, err := k.store.GetAssetByPath(ctx, req.Source, ref.Path)
	if err != nil {
		return c, false, err
	}
	if ref.AssetID == nil || a.ID != *ref.AssetID || a.SHA256 != ref.SHA256 || a.SizeBytes != ref.SizeBytes {
		return c, false, domain.Conflict("source asset no longer matches the recorded build")
	}
	if guard != nil {
		if err := guard.CheckPromotionDownload(ctx, plan.source, a); err != nil {
			return c, false, err
		}
	}
	if err := plan.target.CheckWrite(); err != nil {
		return c, false, err
	}
	existing, err := k.store.GetAssetByPath(ctx, req.Target, ref.Path)
	switch {
	case err == nil:
		if existing.SHA256 == a.SHA256 && existing.SizeBytes == a.SizeBytes {
			return c, true, nil
		}
		return c, false, domain.Conflict("immutable promotion cannot replace different content at the target path")
	case !domain.IsCode(err, domain.ErrCodeNotFound):
		return c, false, err
	}
	if quota := plan.target.QuotaBytes; quota > 0 && a.SizeBytes > quota-used {
		return c, false, domain.QuotaExceeded("target repository storage quota exceeded")
	}
	c.asset = a
	if req.CopyProperties {
		c.properties, err = store.ListAssetProperties(ctx, a.ID)
		if err != nil {
			return c, false, err
		}
	}
	c.properties = mergePromotionProperties(c.properties, req.Properties)
	return c, false, domain.ValidateProperties(c.properties)
}

func mergePromotionProperties(source, overrides []domain.PropertyEntry) []domain.PropertyEntry {
	values := make(map[string]string, len(source)+len(overrides))
	for _, e := range source {
		values[e.Key] = e.Value
	}
	for _, e := range overrides {
		values[e.Key] = e.Value
	}
	items := make([]domain.PropertyEntry, 0, len(values))
	for key, value := range values {
		items = append(items, domain.PropertyEntry{Key: key, Value: value})
	}
	return items
}

func (k *Kernel) copyPromotionBlobs(ctx context.Context, plan promotionPlan) (map[string]domain.Blob, error) {
	if plan.source.PoolID == plan.target.PoolID || len(plan.candidates) == 0 {
		return nil, nil
	}
	source, err := k.blobStoreForPool(ctx, plan.source.PoolID)
	if err != nil {
		return nil, err
	}
	copied := make(map[string]domain.Blob)
	for _, c := range plan.candidates {
		a := c.asset
		if _, exists := copied[a.SHA256]; exists {
			continue
		}
		blob, err := k.copyPromotionBlob(ctx, source, plan.target, a)
		if err != nil {
			return nil, err
		}
		copied[a.SHA256] = blob
	}
	return copied, nil
}

func (k *Kernel) copyPromotionBlob(ctx context.Context, source spi.BlobStore, target domain.Repository, asset domain.Asset) (domain.Blob, error) {
	body, err := source.Open(ctx, asset.ObjectKey())
	if err != nil {
		return domain.Blob{}, domain.StorageError("open promotion source blob", err)
	}
	defer body.Close()
	return k.preparePublicationAsset(ctx, spi.PutAssetRequest{
		Repository: target, RelPath: asset.Path, Body: body, ExpectedSHA256: asset.SHA256,
	})
}

func (k *Kernel) commitPromotion(ctx context.Context, store spi.BuildStore, actor domain.Principal, id domain.BuildID, req PromoteBuildRequest, plan promotionPlan, copied map[string]domain.Blob, result *BuildPromotionResult) error {
	driver, ok := k.formats.Get(plan.target.Format)
	if !ok {
		return domain.UnsupportedFormat(plan.target.Format)
	}
	for _, c := range plan.candidates {
		a := c.asset
		blob := domain.Blob{ID: a.BlobID, PoolID: plan.source.PoolID, StorageKey: a.StorageKey,
			SHA256: a.SHA256, SHA512: a.SHA512, SHA1: a.SHA1, MD5: a.MD5, SizeBytes: a.SizeBytes}
		if plan.source.PoolID != plan.target.PoolID {
			blob = copied[a.SHA256]
			if blob.ID.IsZero() || blob.PoolID != plan.target.PoolID || blob.SizeBytes != a.SizeBytes {
				return domain.Conflict("promotion repositories or candidate assets changed during preparation; retry")
			}
		}
		var coordinate *spi.Coordinate
		if a.ArtifactID != nil {
			art, err := k.store.GetArtifactByID(ctx, plan.source.ID, *a.ArtifactID)
			if err != nil {
				return err
			}
			coordinate = &spi.Coordinate{Namespace: art.Namespace, Name: art.Name, Version: art.Version, Attributes: art.Attributes}
		}
		saved, err := k.recordAsset(ctx, spi.PutAssetRequest{Repository: plan.target, RelPath: a.Path, ContentType: a.ContentType, Coordinate: coordinate}, blob)
		if err != nil {
			return err
		}
		if len(c.properties) != 0 {
			if _, err := store.SaveAssetProperties(ctx, saved.ID, c.properties, false); err != nil {
				return err
			}
		}
	}
	if _, reindex := driver.(spi.ReindexableFormat); reindex && len(plan.candidates) > 0 {
		if _, err := store.EnqueueAsyncJob(ctx, domain.AsyncJob{
			Kind: domain.JobKindMetadataReindex, RepoID: &req.Target, CreatedBy: actor.Username,
		}); err != nil {
			return err
		}
	}
	p, err := store.InsertBuildPromotion(ctx, domain.BuildPromotion{
		ID: domain.NewBuildPromotionID(), BuildID: id, SourceRepositoryID: req.Source, TargetRepositoryID: req.Target,
		Status: "completed", Comment: req.Comment, PromotedCount: len(plan.candidates),
		SkippedCount: len(result.SkippedPaths), PromotedBy: &actor.UserID,
	})
	if err != nil {
		return err
	}
	detail := struct {
		PromotionID        domain.BuildPromotionID `json:"promotionId"`
		SourceRepositoryID domain.RepoID           `json:"sourceRepositoryId"`
		TargetRepositoryID domain.RepoID           `json:"targetRepositoryId"`
		PromotedCount      int                     `json:"promotedCount"`
		SkippedCount       int                     `json:"skippedCount"`
		EnforcePolicyGate  bool                    `json:"enforcePolicyGate"`
	}{p.ID, req.Source, req.Target, p.PromotedCount, p.SkippedCount, !req.SkipPolicyGate}
	if err := k.recordBuildAudit(ctx, actor, "build.promoted", "build", id.String(), detail); err != nil {
		return err
	}
	result.Promotion, result.Status = &p, p.Status
	return nil
}
