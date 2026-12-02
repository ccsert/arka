package core

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const (
	maxVerificationPages = 100_000
)

type VerifyMigrationInput struct {
	SourceRepoName   string
	TargetRepoID     domain.RepoID
	ShadowReadSample int
	MaxDiffItems     int
	AllowExtraInArka *bool
}

type MigrationChecksumMismatch struct {
	Path, Algorithm, RemoteValue, LocalValue string
}

type ShadowReadFailure struct {
	Path, Reason string
}

type VerifyMigrationResult struct {
	SourceID                   domain.MigrationSourceID
	SourceName, SourceRepoName string
	TargetRepoID               domain.RepoID
	TargetRepoName, Format     string
	ReadyForCutover            bool
	ByteVerifiedCount          int64
	Blockers                   []MigrationParityBlocker
	TotalRemote, TotalLocal    int64
	Matched, MissingCount      int64
	SkippedGeneratedCount      int64
	MissingSample              []string
	ChecksumMismatchCount      int64
	ChecksumMismatches         []MigrationChecksumMismatch
	ExtraInArkaCount           int64
	ExtraSample                []string
	ShadowReadChecked          int
	ShadowReadPassed           int
	ShadowReadFailed           int
	ShadowReadFailures         []ShadowReadFailure
	DurationMs                 int64
	VerifiedAt                 time.Time
}

type migrationVerifyAudit struct {
	SourceRepoName        string                `json:"sourceRepoName"`
	TargetRepoID          string                `json:"targetRepoId"`
	ReadyForCutover       bool                  `json:"readyForCutover"`
	MissingCount          int64                 `json:"missingCount"`
	SkippedGeneratedCount int64                 `json:"skippedGeneratedCount"`
	ChecksumMismatchCount int64                 `json:"checksumMismatchCount"`
	ExtraInArkaCount      int64                 `json:"extraInArkaCount"`
	ShadowReadFailed      int                   `json:"shadowReadFailed"`
	BlockerCodes          []MigrationParityCode `json:"blockerCodes,omitempty"`
}

type shadowReadCandidate struct {
	path   string
	remote spi.RemoteAsset
	asset  domain.Asset
}

func (k *Kernel) VerifyMigrationParity(ctx context.Context, actor domain.Principal, sourceID domain.MigrationSourceID, input VerifyMigrationInput) (result VerifyMigrationResult, err error) {
	started := time.Now()
	if err := auth.RequireAdmin(actor); err != nil {
		return result, err
	}
	input.SourceRepoName = strings.TrimSpace(input.SourceRepoName)
	if input.SourceRepoName == "" || input.ShadowReadSample < 0 || input.ShadowReadSample > 100 ||
		input.MaxDiffItems < 0 || input.MaxDiffItems > 200 {
		return result, domain.InvalidInput("invalid migration verification options")
	}
	if input.MaxDiffItems == 0 {
		input.MaxDiffItems = 50
	}
	var target domain.Repository
	defer func() {
		outcome := "failed"
		if err == nil {
			outcome = "not_ready"
			if result.ReadyForCutover {
				outcome = "success"
			}
		}
		var codes []MigrationParityCode
		for _, blocker := range result.Blockers {
			codes = append(codes, blocker.Code)
		}
		k.emit(ctx, actor, "migration.verify", "migration_source", sourceID.String(), outcome, migrationVerifyAudit{
			SourceRepoName: input.SourceRepoName, TargetRepoID: input.TargetRepoID.String(),
			ReadyForCutover: result.ReadyForCutover, MissingCount: result.MissingCount,
			SkippedGeneratedCount: result.SkippedGeneratedCount,
			ChecksumMismatchCount: result.ChecksumMismatchCount, ExtraInArkaCount: result.ExtraInArkaCount,
			ShadowReadFailed: result.ShadowReadFailed, BlockerCodes: codes,
		}, target)
	}()

	source, err := k.store.GetMigrationSource(ctx, sourceID)
	if err != nil {
		return result, err
	}
	driver, ok := k.migrationDrivers.Get(source.Driver)
	if !ok {
		return result, domain.InvalidState("migration driver unavailable")
	}
	target, err = k.store.GetRepository(ctx, input.TargetRepoID)
	if err != nil {
		return result, err
	}
	if target.Type == domain.RepoTypeGroup {
		return result, domain.InvalidInput("migration verification target must be a hosted or proxy repository")
	}
	if !target.Online {
		return result, domain.InvalidState("migration verification target is offline")
	}
	format, ok := k.formats.Get(target.Format)
	if !ok {
		return result, domain.UnsupportedFormat(target.Format)
	}

	// Confirm the source exists even when a driver represents an unknown repository as an empty inventory.
	repositories, err := driver.ListRepositories(ctx, source)
	if err != nil {
		return result, err
	}
	index := slices.IndexFunc(repositories, func(repo spi.RemoteRepository) bool { return repo.Name == input.SourceRepoName })
	if index < 0 {
		return result, domain.NotFound("source repository not found")
	}
	if repositories[index].Format != target.Format {
		return result, domain.InvalidInput("source and target repository formats differ")
	}

	result = VerifyMigrationResult{
		SourceID: source.ID, SourceName: source.Name, SourceRepoName: input.SourceRepoName,
		TargetRepoID: target.ID, TargetRepoName: target.Name, Format: target.Format,
		MissingSample: []string{}, ChecksumMismatches: []MigrationChecksumMismatch{},
		ExtraSample: []string{}, ShadowReadFailures: []ShadowReadFailure{}, Blockers: []MigrationParityBlocker{},
	}
	local := make(map[string]domain.Asset)
	var localPaths []string
	err = k.WalkRepositoryAssets(ctx, target.ID, "", func(asset domain.Asset) error {
		if _, exists := local[asset.Path]; exists {
			return domain.InvalidState("local inventory changed during verification")
		}
		local[asset.Path] = asset
		localPaths = append(localPaths, asset.Path)
		return nil
	})
	if err != nil {
		return result, err
	}
	result.TotalLocal = int64(len(local))
	slices.Sort(localPaths)

	sourcePaths := make(map[string]struct{})
	accounted := make(map[string]struct{})
	derivedPaths := make(map[string]struct{})
	var checksums migrationChecksumIndex
	planner, hasPlanner := format.(spi.MigrationImportPlanner)
	var candidates []shadowReadCandidate
	err = walkVerificationAssets(ctx, driver, source, input.SourceRepoName, func(remote spi.RemoteAsset) error {
		plan, err := planMigrationAsset(format, remote)
		if err != nil && hasPlanner {
			return domain.UpstreamError("invalid source migration path: "+remote.Path, err)
		}
		sourcePath := strings.TrimPrefix(remote.Path, "/")
		if sourcePath == "" {
			return incompleteMigrationInventory("source inventory contains an empty asset path")
		}
		if plan.SkipGenerated {
			result.SkippedGeneratedCount++
			return nil
		}
		if _, exists := sourcePaths[sourcePath]; exists {
			return incompleteMigrationInventory("source inventory contains duplicate asset paths")
		}
		sourcePaths[sourcePath] = struct{}{}
		result.TotalRemote++
		path := plan.TargetPath
		digestless := remoteChecksumKey(remote).value == ""
		var remoteLive migrationLiveDigest
		if digestless && path == "" && hasPlanner {
			var blocker *MigrationParityBlocker
			remoteLive, blocker = readMigrationSourceDigest(ctx, driver, source, remote)
			if blocker != nil {
				result.block(blocker.Code, blocker.Count, blocker.Path, blocker.Detail)
				return nil
			}
			withDigest := remote
			withDigest.SHA256 = remoteLive.sha256
			plan, err = planMigrationAsset(format, withDigest)
			if err != nil {
				return domain.UpstreamError("invalid source migration path: "+remote.Path, err)
			}
			path = plan.TargetPath
		}
		var asset domain.Asset
		var exists bool
		switch {
		case path != "":
			asset, exists = local[path]
		case !hasPlanner:
			path = sourcePath
			asset, exists = local[path]
		default:
			if checksums == nil {
				if len(local) > maxMigrationChecksumAssets {
					return domain.InvalidState("target inventory exceeds the migration checksum index limit")
				}
				checksums = make(migrationChecksumIndex)
				for _, localPath := range localPaths {
					checksums.add(local[localPath])
				}
			}
			path = sourcePath
			key := remoteChecksumKey(remote)
			if digestless {
				key = migrationChecksumKey{"sha256", remoteLive.sha256}
			}
			if matches := checksums[key]; len(matches) > 0 {
				path = matches[0]
				canonical, _, _ := format.ParsePath(remote.Path)
				if slices.Contains(matches, canonical) {
					path = canonical
				} else {
					for _, match := range matches {
						if _, used := accounted[match]; !used {
							path = match
							break
						}
					}
				}
			}
			asset, exists = local[path]
		}
		var sourceBlocker *MigrationParityBlocker
		if digestless && remoteLive.sha256 == "" {
			remoteLive, sourceBlocker = readMigrationSourceDigest(ctx, driver, source, remote)
			if sourceBlocker != nil {
				result.block(sourceBlocker.Code, sourceBlocker.Count, sourceBlocker.Path, sourceBlocker.Detail)
			}
		}
		if !exists {
			result.MissingCount++
			if len(result.MissingSample) < input.MaxDiffItems {
				result.MissingSample = append(result.MissingSample, path)
			}
			return nil
		}

		accounted[path] = struct{}{}
		if digestless {
			if sourceBlocker != nil {
				return nil
			}
			targetLive, blocker := k.readMigrationTargetDigest(ctx, target, path, asset)
			if blocker != nil {
				result.block(blocker.Code, blocker.Count, blocker.Path, blocker.Detail)
				return nil
			}
			if remoteLive != targetLive {
				result.recordChecksumMismatch(input.MaxDiffItems, remoteLive.mismatch(targetLive, path))
				return nil
			}
		} else if mismatch, matches := compareMigrationChecksum(remote, asset, path); !matches {
			result.recordChecksumMismatch(input.MaxDiffItems, mismatch)
			return nil
		}
		if hasPlanner {
			if localPlan, err := planner.PlanMigrationAsset(spi.RemoteAsset{
				Path: path, ContentType: asset.ContentType, SHA256: asset.SHA256,
			}); err == nil {
				for _, derived := range localPlan.DerivedPaths {
					derivedPaths[derived] = struct{}{}
				}
				for _, alias := range localPlan.DigestAliases {
					candidate, found := local[alias]
					if !found {
						result.MissingCount++
						if len(result.MissingSample) < input.MaxDiffItems {
							result.MissingSample = append(result.MissingSample, alias)
						}
						return nil
					}
					if candidate.SHA256 != asset.SHA256 || candidate.SizeBytes != asset.SizeBytes {
						result.recordChecksumMismatch(input.MaxDiffItems, MigrationChecksumMismatch{alias, "sha256", asset.SHA256, candidate.SHA256})
						return nil
					}
				}
			}
		}
		result.Matched++
		if digestless {
			result.ByteVerifiedCount++
		}
		if input.ShadowReadSample > 0 && !digestless {
			at, _ := slices.BinarySearchFunc(candidates, path, func(candidate shadowReadCandidate, path string) int {
				return strings.Compare(candidate.path, path)
			})
			if at < input.ShadowReadSample {
				candidates = slices.Insert(candidates, at, shadowReadCandidate{path: path, remote: remote, asset: asset})
				if len(candidates) > input.ShadowReadSample {
					candidates = candidates[:input.ShadowReadSample]
				}
			}
		}
		return nil
	})
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if blocker, ok := errors.AsType[MigrationParityBlocker](err); ok && blocker.Code == parityInventoryIncomplete {
		result.block(blocker.Code, blocker.Count, blocker.Path, blocker.Detail)
		// The partial source snapshot cannot establish which target paths are extra.
		return result.finish(started, input.AllowExtraInArka), nil
	}
	if err != nil {
		return result, err
	}

	for _, path := range localPaths {
		if _, exists := accounted[path]; !exists {
			if _, derived := derivedPaths[path]; derived {
				continue
			}
			if hasPlanner {
				plan, err := planner.PlanMigrationAsset(spi.RemoteAsset{Path: path, ContentType: local[path].ContentType})
				if err == nil && plan.SkipGenerated {
					continue
				}
			}
			result.ExtraInArkaCount++
			if len(result.ExtraSample) < input.MaxDiffItems {
				result.ExtraSample = append(result.ExtraSample, path)
			}
		}
	}

	for _, candidate := range candidates {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		blocker := k.verifyShadowRead(ctx, driver, source, target, candidate)
		result.ShadowReadChecked++
		if blocker == nil {
			result.ShadowReadPassed++
			continue
		}
		result.ShadowReadFailed++
		result.block(blocker.Code, blocker.Count, blocker.Path, blocker.Detail)
		if len(result.ShadowReadFailures) < input.MaxDiffItems {
			result.ShadowReadFailures = append(result.ShadowReadFailures, ShadowReadFailure{candidate.path, blocker.Detail})
		}
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}

	return result.finish(started, input.AllowExtraInArka), nil
}

func (r *VerifyMigrationResult) recordChecksumMismatch(limit int, mismatch MigrationChecksumMismatch) {
	r.ChecksumMismatchCount++
	if len(r.ChecksumMismatches) < limit {
		r.ChecksumMismatches = append(r.ChecksumMismatches, mismatch)
	}
}

func (r VerifyMigrationResult) finish(started time.Time, allowExtra *bool) VerifyMigrationResult {
	if r.MissingCount > 0 {
		r.block(parityAssetMissing, r.MissingCount, r.MissingSample[0], "source asset or required alias is missing from the target")
	}
	if r.ChecksumMismatchCount > 0 {
		r.block(parityDigestMismatch, r.ChecksumMismatchCount, r.ChecksumMismatches[0].Path, "source and target checksums or byte lengths differ")
	}
	if allowExtra != nil && !*allowExtra && r.ExtraInArkaCount > 0 {
		r.block(parityExtraAsset, r.ExtraInArkaCount, r.ExtraSample[0], "target contains paths absent from the source inventory")
	}
	r.ReadyForCutover = len(r.Blockers) == 0
	r.VerifiedAt = time.Now().UTC()
	r.DurationMs = r.VerifiedAt.Sub(started).Milliseconds()
	return r
}

func walkVerificationAssets(ctx context.Context, driver spi.MigrationSourceDriver, source domain.MigrationSource, name string, visit func(spi.RemoteAsset) error) error {
	tokens := make(map[string]struct{})
	token := ""
	for range maxVerificationPages {
		if err := ctx.Err(); err != nil {
			return err
		}
		page, err := driver.ListAssets(ctx, source, name, token)
		if err := ctx.Err(); err != nil {
			return err
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		if err != nil {
			return incompleteMigrationInventory(cutoverReason(err))
		}
		if page.InventoryMissing {
			return incompleteMigrationInventory("source asset page is incomplete")
		}
		next := page.ContinuationToken
		if _, repeated := tokens[next]; repeated {
			return incompleteMigrationInventory("source inventory repeated a continuation token")
		}
		for _, asset := range page.Items {
			if err := visit(asset); err != nil {
				return err
			}
		}
		if next == "" {
			return nil
		}
		tokens[next] = struct{}{}
		token = next
	}
	return incompleteMigrationInventory("source inventory exceeded the verification page limit")
}

func (k *Kernel) verifyShadowRead(ctx context.Context, driver spi.MigrationSourceDriver, source domain.MigrationSource, target domain.Repository, candidate shadowReadCandidate) *MigrationParityBlocker {
	want, blocker := readMigrationSourceDigest(ctx, driver, source, candidate.remote)
	if blocker != nil {
		return blocker
	}
	got, blocker := k.readMigrationTargetDigest(ctx, target, candidate.path, candidate.asset)
	if blocker != nil {
		return blocker
	}
	if want != got {
		return &MigrationParityBlocker{
			Code: parityDigestMismatch, Count: 1, Path: candidate.path, Detail: "live SHA-256 or byte length differs",
		}
	}
	return nil
}
