package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (k *Kernel) reconcileCutoverAssets(ctx context.Context, actor domain.Principal, src domain.MigrationSource, target domain.Repository,
	driver spi.MigrationSourceDriver, format spi.FormatDriver, store spi.MigrationCutoverStore, state *spi.MigrationCutoverState) error {
	retry := state.Mode == "retry"
	var selected map[string]bool
	if retry {
		keys, err := store.FailedMigrationKeys(ctx, state.Job.ID, state.Retry)
		if err != nil {
			return err
		}
		selected = make(map[string]bool, len(keys))
		for _, key := range keys {
			selected[key] = true
		}
	}
	importCtx := auth.WithAssetOrigin(auth.WithPrincipal(ctx, actor), "migration")
	const batchSize = 128
	batch := make([]spi.RemoteAsset, 0, batchSize)
	seen := make(map[string]struct{})
	flush := func() error {
		if err := k.cutoverAssetBatch(importCtx, src, target, driver, format, store, state, batch, retry); err != nil {
			return err
		}
		batch = batch[:0]
		return nil
	}
	err := walkVerificationAssets(ctx, driver, src, state.Job.SourceRepoName, func(remote spi.RemoteAsset) error {
		remote.Path = strings.TrimLeft(remote.Path, "/")
		if retry && !selected[remote.Path] {
			return nil
		}
		if remote.Path == "" || len(remote.Path) > 4096 || strings.ContainsRune(remote.Path, 0) {
			return incompleteMigrationInventory("source inventory contains an invalid migration asset identifier")
		}
		if _, exists := seen[remote.Path]; exists {
			return incompleteMigrationInventory("source inventory contains duplicate asset paths")
		}
		seen[remote.Path] = struct{}{}
		batch = append(batch, remote)
		if len(batch) == batchSize {
			return flush()
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := flush(); err != nil {
		return err
	}
	if !retry {
		return store.MarkMissingMigrationAssets(ctx, *state)
	}
	keys := make([]string, 0, len(selected))
	for key := range selected {
		if _, found := seen[key]; !found {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	missing := make([]spi.MigrationItem, 0, min(len(keys), batchSize))
	for _, key := range keys {
		state.Job.TotalDiscovered++
		state.Job.FailedCount++
		missing = append(missing, spi.MigrationItem{Kind: spi.MigrationAsset, Key: key, Status: spi.MigrationFailed, Reason: "selected asset is no longer in the source inventory"})
		if len(missing) == batchSize {
			if err := store.RecordMigrationItems(ctx, *state, missing, true); err != nil {
				return err
			}
			missing = missing[:0]
		}
	}
	return store.RecordMigrationItems(ctx, *state, missing, true)
}

func (k *Kernel) cutoverAssetBatch(ctx context.Context, src domain.MigrationSource, target domain.Repository, driver spi.MigrationSourceDriver,
	format spi.FormatDriver, store spi.MigrationCutoverStore, state *spi.MigrationCutoverState, batch []spi.RemoteAsset, retry bool) error {
	if len(batch) == 0 {
		return nil
	}
	plans, existing, err := k.planMigrationPage(ctx, format, target.ID, batch)
	if err != nil {
		return err
	}
	inventory := &migrationPageInventory{repo: target.ID, assets: existing}
	importCtx := ctx
	if existing != nil {
		importCtx = context.WithValue(ctx, migrationInventoryKey{}, inventory)
	}
	items := make([]spi.MigrationItem, 0, len(batch))
	for n, remote := range batch {
		if err := ctx.Err(); err != nil {
			return err
		}
		state.Job.TotalDiscovered++
		item := spi.MigrationItem{Kind: spi.MigrationAsset, Key: remote.Path, SourceModifiedAt: remote.ModifiedAt, Status: spi.MigrationSucceeded}
		result, skipped, err := k.reconcileCutoverAsset(importCtx, src, target, driver, format, remote, plans[n], inventory)
		switch {
		case err != nil:
			if err := ctx.Err(); err != nil {
				return err
			}
			item.Attempted = true
			item.Status, item.Reason = spi.MigrationFailed, cutoverReason(err)
			state.Job.FailedCount++
			state.Job.LastError = item.Reason
			if blocker, ok := errors.AsType[MigrationParityBlocker](err); ok {
				item.Reason = migrationParityReason(blocker)
			}
		case skipped:
			item.Status, item.Reason = spi.MigrationSkipped, "protocol regenerates this source metadata"
			state.Job.SkippedCount++
		case result == nil:
			state.Job.SkippedCount++
		default:
			item.Attempted = true
			state.Job.ImportedCount++
			state.Job.BytesTransferred += result.SizeBytes
		}
		items = append(items, item)
	}
	return store.RecordMigrationItems(ctx, *state, items, retry)
}

func (k *Kernel) reconcileCutoverAsset(ctx context.Context, src domain.MigrationSource, target domain.Repository, driver spi.MigrationSourceDriver,
	format spi.FormatDriver, remote spi.RemoteAsset, planned plannedImport, inventory *migrationPageInventory) (*domain.Asset, bool, error) {
	if planned.err != nil {
		return nil, false, fmt.Errorf("plan asset: %w", planned.err)
	}
	plan := planned.plan
	if plan.SkipGenerated {
		return nil, true, nil
	}
	digest := remoteChecksumKey(remote)
	digestless := digest.value == ""
	evidence := remote
	var sourceLive migrationLiveDigest
	var err error
	if digestless {
		var blocker *MigrationParityBlocker
		sourceLive, blocker = readMigrationSourceDigest(ctx, driver, src, remote)
		if blocker != nil {
			return nil, false, *blocker
		}
		evidence.SHA256, evidence.SizeBytes, evidence.SizeKnown = sourceLive.sha256, sourceLive.size, true
		if plan.TargetPath == "" {
			plan, err = planMigrationAsset(format, evidence)
			if err != nil {
				return nil, false, err
			}
		}
	}
	targetPath := plan.TargetPath
	if targetPath == "" {
		targetPath, _, err = format.ParsePath(remote.Path)
		if err != nil {
			return nil, false, err
		}
	}
	stored, found := inventory.lookup(targetPath)
	if !found && (inventory.assets == nil || plan.TargetPath == "" || digestless) {
		stored, err = k.store.GetAssetByPath(ctx, target.ID, targetPath)
		if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
			return nil, false, err
		}
		found = err == nil
	}
	matches := found && cutoverDigestMatches(evidence, stored)
	if matches && digestless {
		targetLive, blocker := k.readMigrationTargetDigest(ctx, target, targetPath, stored)
		if blocker != nil {
			return nil, false, *blocker
		}
		matches = sourceLive == targetLive
	}
	if matches {
		ok, err := k.cutoverDigestAliasesMatch(ctx, target.ID, format, stored)
		if err != nil || ok {
			return nil, false, err
		}
	}
	// Keep the original download metadata so source-driver transformations
	// are identical to those used while gathering the live evidence.
	var expectedSize *int64
	if evidence.SizeKnown || evidence.SizeBytes > 0 {
		expectedSize = &evidence.SizeBytes
	}
	result := k.importMigrationAssetWithChecksum(ctx, driver, format, src, target, remote, targetPath, remoteChecksumKey(evidence), expectedSize)
	if result.err != nil {
		if blocker, ok := errors.AsType[MigrationParityBlocker](result.err); ok {
			if !digestless {
				blocker.Detail = fmt.Sprintf("%s evidence rejected: %s", digest.algorithm, blocker.Detail)
			}
			return nil, false, blocker
		}
		if digestless && result.sourceReadFailed {
			return nil, false, MigrationParityBlocker{
				Code: parityByteReadFailed, Count: 1, Path: remote.Path, Detail: "could not read the source stream during import",
			}
		}
		if domain.IsCode(result.err, domain.ErrCodeChecksumMismatch) {
			return nil, false, MigrationParityBlocker{
				Code: parityDigestMismatch, Count: 1, Path: remote.Path, Detail: cutoverReason(result.err),
			}
		}
		return nil, false, result.err
	}
	if !cutoverDigestMatches(evidence, result.asset) {
		return nil, false, MigrationParityBlocker{
			Code: parityDigestMismatch, Count: 1, Path: remote.Path, Detail: "stored asset checksum or size differs from Nexus",
		}
	}
	if digestless {
		if _, blocker := k.readMigrationTargetDigest(ctx, target, result.asset.Path, result.asset); blocker != nil {
			return nil, false, *blocker
		}
	}
	aliasesOK, err := k.cutoverDigestAliasesMatch(ctx, target.ID, format, result.asset)
	if err != nil {
		return nil, false, err
	}
	if !aliasesOK {
		return nil, false, domain.ChecksumMismatch("one or more required digest aliases are missing or differ")
	}
	return &result.asset, false, nil
}

func (k *Kernel) cutoverDigestAliasesMatch(ctx context.Context, repo domain.RepoID, format spi.FormatDriver, asset domain.Asset) (bool, error) {
	plan, err := planMigrationAsset(format, spi.RemoteAsset{Path: asset.Path, ContentType: asset.ContentType, SHA256: asset.SHA256})
	if err != nil {
		return false, err
	}
	for _, path := range plan.DigestAliases {
		alias, err := k.store.GetAssetByPath(ctx, repo, path)
		if domain.IsCode(err, domain.ErrCodeNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if alias.SHA256 != asset.SHA256 || alias.SizeBytes != asset.SizeBytes {
			return false, nil
		}
	}
	return true, nil
}

func cutoverDigestMatches(remote spi.RemoteAsset, stored domain.Asset) bool {
	_, matches := compareMigrationChecksum(remote, stored, stored.Path)
	return matches
}
