package core

import (
	"bytes"
	"context"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type recoveryIndexPlan struct {
	writes      []spi.PutAssetRequest
	delta, peak int64
}

func (k *Kernel) previewRecovery(ctx context.Context, store spi.RecoveryStore, repo domain.Repository, r domain.RestoreRequest) (domain.RestoreSummary, error) {
	summary, err := store.PreviewRestore(ctx, r)
	driver, _ := k.formats.Get(repo.Format)
	_, hasDependencies := driver.(spi.ReferenceGraphInspector)
	if err != nil || (!hasDependencies && summary.MetadataFiles == 0) || summary.Token.IsZero() {
		return summary, err
	}
	// Compute exact index sizes with the same planner as confirmation. Nothing
	// is uploaded or written to the catalog during this pass.
	r.Token = summary.Token
	batch, err := store.LoadRecoveryBatch(ctx, r)
	if err != nil {
		return domain.RestoreSummary{}, err
	}
	summary.Dependencies, err = k.recoveryDependencies(ctx, repo, driver, batch)
	if err != nil {
		return domain.RestoreSummary{}, err
	}
	if summary.Dependencies != nil && !summary.Dependencies.Complete {
		summary.Token = domain.RetentionPlanID{}
		summary.ExpiresAt = time.Time{}
		return summary, nil
	}
	plan, err := k.planRecoveryIndexes(ctx, repo, driver, batch)
	if err != nil {
		return domain.RestoreSummary{}, err
	}
	summary.MetadataBytesDelta = plan.delta
	if summary.QuotaBytes > 0 && plan.peak > summary.QuotaBytes-summary.UsedBytes-summary.Bytes {
		summary.Token = domain.RetentionPlanID{}
		summary.ExpiresAt = time.Time{}
	}
	return summary, nil
}

// The preview pins the repository revision. LockRecoveryBatch checks it again
// before any file or index can be committed, including concurrent restores.
func (k *Kernel) planRecoveryIndexes(ctx context.Context, repo domain.Repository, driver spi.FormatDriver, batch domain.RecoveryBatch) (recoveryIndexPlan, error) {
	var plan recoveryIndexPlan
	if len(batch.Metadata) == 0 {
		return recoveryIndexPlan{}, nil
	}
	planner, ok := driver.(spi.RecoveryMetadataPlanner)
	if !ok {
		return recoveryIndexPlan{}, domain.InvalidState("format cannot rebuild recovery indexes")
	}
	allowed := make(map[string]string, len(batch.Metadata))
	for _, m := range batch.Metadata {
		allowed[m.Path] = m.SHA256
	}
	changes, err := planner.PlanRecoveryMetadata(batch.Files, batch.Metadata, func(prefix string, visit func(domain.Asset) error) error {
		return k.WalkRepositoryAssets(ctx, repo.ID, prefix, visit)
	})
	if err != nil {
		return recoveryIndexPlan{}, err
	}
	if len(changes) != len(batch.Metadata) {
		return recoveryIndexPlan{}, domain.Conflict("incomplete recovery indexes")
	}

	for _, item := range changes {
		expected, ok := allowed[item.Path]
		if !ok || expected == "" {
			return recoveryIndexPlan{}, domain.Conflict("unexpected recovery index")
		}
		delete(allowed, item.Path)
		current, err := k.store.GetAssetByPath(ctx, repo.ID, item.Path)
		if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
			return recoveryIndexPlan{}, err
		}
		if err != nil || current.SHA256 != expected {
			return recoveryIndexPlan{}, domain.Conflict("recovery index changed; preview again")
		}
		plan.delta += int64(len(item.Data)) - current.SizeBytes
		plan.peak = max(plan.peak, plan.delta)
		plan.writes = append(plan.writes, spi.PutAssetRequest{Repository: repo, RelPath: item.Path, ContentType: item.ContentType, Body: bytes.NewReader(item.Data)})
	}
	return plan, nil
}
