package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (k *Kernel) SupportsRetentionRecovery(repo domain.Repository) bool {
	if k.formats == nil || repo.Type != domain.RepoTypeHosted {
		return false
	}
	d, ok := k.formats.Get(repo.Format)
	return ok && d.Descriptor().Capabilities.RetentionRecovery
}

func (k *Kernel) recoveryAccess(ctx context.Context, actor domain.Principal, id domain.RepoID) (spi.RecoveryStore, domain.Repository, error) {
	var empty domain.Repository
	if err := auth.RequireAdmin(actor); err != nil {
		return nil, empty, err
	}
	if actor.UserID.IsZero() || !actor.PublishRepoID.IsZero() {
		return nil, empty, domain.Forbidden("identified administrator required")
	}
	store, ok := k.store.(spi.RecoveryStore)
	if !ok {
		return nil, empty, domain.InvalidState("retention recovery unavailable")
	}
	repo, err := k.store.GetRepository(ctx, id)
	if err != nil {
		return nil, empty, err
	}
	if !k.SupportsRetentionRecovery(repo) {
		return nil, empty, domain.InvalidInput("repository does not support retention recovery")
	}
	return store, repo, nil
}

func (k *Kernel) SetRecoveryDays(ctx context.Context, actor domain.Principal, id domain.RepoID, expected time.Time, days int) error {
	store, _, err := k.recoveryAccess(ctx, actor, id)
	if err != nil {
		return err
	}
	return store.SetRecoveryDays(ctx, id, expected, days)
}

// An absent token is preview only. Keep object I/O out of the publication
// transaction. The DB holds the exact blob generation until commit or expiry.
func (k *Kernel) RestoreRetention(ctx context.Context, actor domain.Principal, r domain.RestoreRequest) (domain.RestoreSummary, error) {
	var empty domain.RestoreSummary
	store, repo, err := k.recoveryAccess(ctx, actor, r.RepoID)
	if err != nil {
		return empty, err
	}
	r.ActorID = actor.UserID
	if !repo.Online {
		return empty, domain.Conflict("repository is offline")
	}
	if err := repo.CheckWrite(); err != nil {
		return empty, err
	}
	ctx = auth.WithPrincipal(ctx, actor)
	if r.Token.IsZero() {
		return k.previewRecovery(ctx, store, repo, r)
	}
	batch, err := store.LoadRecoveryBatch(ctx, r)
	if err != nil {
		return empty, err
	}
	if batch.Summary.RestoredAt != nil {
		return batch.Summary, nil
	}
	bs, err := k.ResolveBlobStore(ctx, repo.PoolID)
	if err != nil {
		return empty, err
	}
	driver, _ := k.formats.Get(repo.Format)
	verified := make(map[domain.BlobID]bool)
	requests := make([]spi.PutAssetRequest, len(batch.Files))
	dependencies, err := k.recoveryDependencies(ctx, repo, driver, batch)
	if err != nil {
		return empty, err
	}
	if dependencies != nil && !dependencies.Complete {
		return empty, domain.Conflict("missing or invalid dependencies; nothing restored")
	}
	for i, f := range batch.Files {
		rel, coord, err := driver.ParsePath(f.Path)
		if err != nil || rel != f.Path || f.Blob.PoolID != repo.PoolID {
			return empty, domain.Conflict("stored file no longer matches the repository")
		}
		// The published coordinate can carry metadata which is not encoded
		// in a filename (including scoped version and package attributes).
		if f.Unlinked {
			coord = nil
		} else if art := f.Artifact; art != nil {
			coord = &spi.Coordinate{Namespace: art.Namespace, Name: art.Name, Version: art.Version, Attributes: art.Attributes}
		}
		if err := k.authorizeAssetMutation(ctx, repo, rel, coord); err != nil {
			return empty, err
		}
		if !verified[f.Blob.ID] {
			if err := verifyRecoveryBlob(ctx, bs, f.Blob); err != nil {
				return empty, err
			}
			verified[f.Blob.ID] = true
		}
		requests[i] = spi.PutAssetRequest{Repository: repo, RelPath: rel, ContentType: f.ContentType, Coordinate: coord}
	}
	indexPlan, err := k.planRecoveryIndexes(ctx, repo, driver, batch)
	if err != nil {
		return empty, err
	}
	var indexes []func(context.Context) (domain.Asset, error)
	for _, req := range indexPlan.writes {
		commit, err := k.PrepareAsset(ctx, req)
		if err != nil {
			return empty, err
		}
		indexes = append(indexes, commit)
	}
	var receipt domain.RestoreSummary
	err = k.WithPreparedPublication(ctx, repo.ID, nil, func(tx context.Context) error {
		if err := k.RecheckAdmin(tx, actor); err != nil {
			return err
		}
		current, err := k.store.GetRepository(tx, repo.ID)
		if err != nil {
			return err
		}
		if !current.Online || current.Format != repo.Format || current.PoolID != repo.PoolID || !k.SupportsRetentionRecovery(current) {
			return domain.Conflict("repository changed during recovery")
		}
		receipt, err = store.LockRecoveryBatch(tx, r)
		if err != nil || receipt.RestoredAt != nil {
			return err
		}
		for i, req := range requests {
			if _, err := k.recordAsset(tx, req, batch.Files[i].Blob, false); err != nil {
				return err
			}
		}
		for _, commit := range indexes {
			if _, err := commit(tx); err != nil {
				return err
			}
		}
		receipt.Dependencies = dependencies
		receipt.MetadataBytesDelta = indexPlan.delta
		at, err := store.CompleteRestore(tx, r, int64(len(requests)))
		if err == nil {
			receipt.RestoredAt = &at
		}
		return err
	}, nil)
	if err != nil {
		return empty, err
	}
	return receipt, nil
}

func verifyRecoveryBlob(ctx context.Context, bs spi.BlobStore, b domain.Blob) error {
	rd, err := bs.Open(ctx, b.ObjectKey())
	if err != nil {
		return domain.StorageError("open protected object", err)
	}
	h := sha256.New()
	n, err := io.Copy(h, rd)
	closeErr := rd.Close()
	if err != nil {
		return domain.StorageError("read protected object", err)
	}
	if closeErr != nil {
		return domain.StorageError("close protected object", closeErr)
	}
	if n != b.SizeBytes || hex.EncodeToString(h.Sum(nil)) != b.SHA256 {
		return domain.Conflict("protected object failed integrity verification")
	}
	return nil
}

func (k *Kernel) manualRecoveryDays(ctx context.Context, repo domain.Repository) (int, error) {
	if !k.SupportsRetentionRecovery(repo) {
		return 0, nil
	}
	store, ok := k.store.(spi.ManualRecoveryStore)
	if !ok {
		return 0, domain.InvalidState("manual recovery unavailable")
	}
	return store.ManualRecoveryDays(ctx, repo.ID)
}

func (k *Kernel) holdManualDeletion(ctx context.Context, repo domain.Repository, actor domain.UserID, target string, days int, ids []domain.AssetID) error {
	if days == 0 {
		return nil
	}
	if !k.SupportsRetentionRecovery(repo) {
		return domain.InvalidInput("repository does not support manual recovery")
	}
	store, ok := k.store.(spi.ManualRecoveryStore)
	if !ok {
		return domain.InvalidState("manual recovery unavailable")
	}
	return store.HoldManualDeletion(ctx, spi.ManualDeletion{RepoID: repo.ID, ActorID: actor, Target: target, Days: days, IDs: ids})
}
