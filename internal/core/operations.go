package core

import (
	"context"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func quotaWarnPercent(percent int) int {
	if percent == 0 {
		return 80
	}
	return percent
}

func validateQuota(bytes int64, warn *int) error {
	if bytes < 0 || *warn < 0 || *warn > 100 {
		return domain.InvalidInput("quota bytes must be nonnegative and warning percentage must be between 0 and 100")
	}
	*warn = quotaWarnPercent(*warn)
	return nil
}

type quotaAuditDetail struct {
	ProjectedBytes int64 `json:"projectedBytes"`
	QuotaBytes     int64 `json:"quotaBytes"`
}

func readinessCheck(ctx context.Context, name string, probe func(context.Context) error) domain.ReadinessCheck {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	start := time.Now()
	err := probe(ctx)
	check := domain.ReadinessCheck{Name: name, Status: "ok", LatencyMs: time.Since(start).Milliseconds(), Message: "connection healthy"}
	if err != nil {
		check.Status = "error"
		check.Message = "connection check failed"
	}
	return check
}

func (k *Kernel) CheckReadiness(ctx context.Context, replicaID string) domain.ReadinessStatus {
	status := domain.ReadinessStatus{Status: "ready", ReplicaID: replicaID}
	if k.store == nil {
		status.Status = "not_ready"
		return status
	}
	status.Checks = []domain.ReadinessCheck{
		readinessCheck(ctx, "postgres", k.store.Health),
		readinessCheck(ctx, "blob_store", func(ctx context.Context) error {
			id, err := k.resolveDefaultPoolID(ctx)
			if err != nil {
				return err
			}
			store, err := k.blobStoreForPool(ctx, id)
			if err != nil {
				return err
			}
			return store.Health(ctx)
		}),
	}
	for _, check := range status.Checks {
		if check.Status != "ok" {
			status.Status = "not_ready"
			break
		}
	}
	return status
}

func (k *Kernel) ReindexRepository(ctx context.Context, actor domain.Principal, id domain.RepoID) (spi.ReindexResult, error) {
	if err := auth.RequireAdmin(actor); err != nil {
		return spi.ReindexResult{}, err
	}
	repo, err := k.store.GetRepository(ctx, id)
	if err != nil {
		return spi.ReindexResult{}, err
	}
	driver, ok := k.formats.Get(repo.Format)
	if !ok {
		return spi.ReindexResult{}, domain.UnsupportedFormat(repo.Format)
	}
	return k.reindexRepository(ctx, actor, repo, driver)
}

// reindexRepository runs after authorization or from a previously authorized job.
func (k *Kernel) reindexRepository(ctx context.Context, actor domain.Principal, repo domain.Repository, driver spi.FormatDriver) (result spi.ReindexResult, err error) {
	if reindexer, ok := driver.(spi.ReindexableFormat); ok && repo.Type == domain.RepoTypeHosted {
		result, err = reindexer.ReindexRepository(spi.WithInternalAssetRead(ctx), k, repo)
	} else {
		_, result.ArtifactsIndexed, err = k.store.ListArtifacts(ctx, repo.ID, "", 1, 0)
		if err == nil && result.ArtifactsIndexed == 0 {
			result.ArtifactsIndexed, _, err = k.store.RepositoryStats(ctx, repo.ID)
		}
		result.Detail = "counted repository content"
	}
	outcome := "success"
	if err != nil {
		outcome = "failed"
	}
	k.emit(ctx, actor, "repository.reindex", "repository", repo.ID.String(), outcome, result)
	return result, err
}

func (k *Kernel) WalkRepositoryAssets(ctx context.Context, id domain.RepoID, prefix string, visit func(domain.Asset) error) error {
	const pageSize = 200
	for offset := 0; ; {
		assets, total, err := k.store.ListAssets(ctx, id, prefix, pageSize, offset)
		if err != nil {
			return err
		}
		for _, asset := range assets {
			if err := visit(asset); err != nil {
				return err
			}
		}
		offset += len(assets)
		if len(assets) < pageSize || int64(offset) >= total {
			return nil
		}
	}
}
