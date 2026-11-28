package core

import (
	"context"
	"crypto/sha256"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const (
	maxVerificationPages = 100_000
	maxShadowReadBytes   = 64 << 20
)

type VerifyMigrationInput struct {
	requireAssetInventory bool
	SourceRepoName        string
	TargetRepoID          domain.RepoID
	ShadowReadSample      int
	MaxDiffItems          int
	AllowExtraInArka      *bool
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
	SourceRepoName        string `json:"sourceRepoName"`
	TargetRepoID          string `json:"targetRepoId"`
	ReadyForCutover       bool   `json:"readyForCutover"`
	MissingCount          int64  `json:"missingCount"`
	SkippedGeneratedCount int64  `json:"skippedGeneratedCount"`
	ChecksumMismatchCount int64  `json:"checksumMismatchCount"`
	ExtraInArkaCount      int64  `json:"extraInArkaCount"`
	ShadowReadFailed      int    `json:"shadowReadFailed"`
}

type shadowReadCandidate struct {
	path   string
	remote spi.RemoteAsset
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
	defer func() {
		outcome := "failed"
		if err == nil {
			outcome = "not_ready"
			if result.ReadyForCutover {
				outcome = "success"
			}
		}
		k.emit(ctx, actor, "migration.verify", "migration_source", sourceID.String(), outcome, migrationVerifyAudit{
			SourceRepoName: input.SourceRepoName, TargetRepoID: input.TargetRepoID.String(),
			ReadyForCutover: result.ReadyForCutover, MissingCount: result.MissingCount,
			SkippedGeneratedCount: result.SkippedGeneratedCount,
			ChecksumMismatchCount: result.ChecksumMismatchCount, ExtraInArkaCount: result.ExtraInArkaCount,
			ShadowReadFailed: result.ShadowReadFailed,
		})
	}()

	source, err := k.store.GetMigrationSource(ctx, sourceID)
	if err != nil {
		return result, err
	}
	driver, ok := k.migrationDrivers.Get(source.Driver)
	if !ok {
		return result, domain.InvalidState("migration driver unavailable")
	}
	target, err := k.store.GetRepository(ctx, input.TargetRepoID)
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
		ExtraSample: []string{}, ShadowReadFailures: []ShadowReadFailure{},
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
	err = walkVerificationAssets(ctx, driver, source, input.SourceRepoName, input.requireAssetInventory, func(remote spi.RemoteAsset) error {
		plan, err := planMigrationAsset(format, remote)
		if err != nil && hasPlanner {
			return domain.UpstreamError("invalid source migration path: "+remote.Path, err)
		}
		sourcePath := strings.TrimPrefix(remote.Path, "/")
		if sourcePath == "" {
			return domain.UpstreamError("source inventory contains an empty asset path", nil)
		}
		if plan.SkipGenerated {
			result.SkippedGeneratedCount++
			return nil
		}
		if _, exists := sourcePaths[sourcePath]; exists {
			return domain.UpstreamError("source inventory contains duplicate asset paths", nil)
		}
		sourcePaths[sourcePath] = struct{}{}
		result.TotalRemote++
		path := plan.TargetPath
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
			if matches := checksums[remoteChecksumKey(remote)]; len(matches) > 0 {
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
				asset, exists = local[path]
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
		algorithm, want, got := migrationChecksum(remote, asset)
		if !strings.EqualFold(want, got) {
			result.ChecksumMismatchCount++
			if len(result.ChecksumMismatches) < input.MaxDiffItems {
				result.ChecksumMismatches = append(result.ChecksumMismatches, MigrationChecksumMismatch{path, algorithm, want, got})
			}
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
						result.ChecksumMismatchCount++
						if len(result.ChecksumMismatches) < input.MaxDiffItems {
							result.ChecksumMismatches = append(result.ChecksumMismatches, MigrationChecksumMismatch{alias, "sha256", asset.SHA256, candidate.SHA256})
						}
						return nil
					}
				}
			}
		}
		result.Matched++
		if input.ShadowReadSample > 0 {
			at, _ := slices.BinarySearchFunc(candidates, path, func(candidate shadowReadCandidate, path string) int {
				return strings.Compare(candidate.path, path)
			})
			if at < input.ShadowReadSample {
				candidates = slices.Insert(candidates, at, shadowReadCandidate{path: path, remote: remote})
				if len(candidates) > input.ShadowReadSample {
					candidates = candidates[:input.ShadowReadSample]
				}
			}
		}
		return nil
	})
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
		reason := k.verifyShadowRead(ctx, driver, source, target, candidate)
		result.ShadowReadChecked++
		if reason == "" {
			result.ShadowReadPassed++
			continue
		}
		result.ShadowReadFailed++
		if len(result.ShadowReadFailures) < input.MaxDiffItems {
			result.ShadowReadFailures = append(result.ShadowReadFailures, ShadowReadFailure{candidate.path, reason})
		}
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}

	allowExtra := input.AllowExtraInArka == nil || *input.AllowExtraInArka
	result.ReadyForCutover = result.MissingCount == 0 && result.ChecksumMismatchCount == 0 &&
		result.ShadowReadFailed == 0 && (allowExtra || result.ExtraInArkaCount == 0)
	result.VerifiedAt = time.Now().UTC()
	result.DurationMs = result.VerifiedAt.Sub(started).Milliseconds()
	return result, nil
}

func walkVerificationAssets(ctx context.Context, driver spi.MigrationSourceDriver, source domain.MigrationSource, name string, requireInventory bool, visit func(spi.RemoteAsset) error) error {
	tokens := make(map[string]struct{})
	token := ""
	for range maxVerificationPages {
		if err := ctx.Err(); err != nil {
			return err
		}
		page, err := driver.ListAssets(ctx, source, name, token)
		if err != nil {
			return err
		}
		if requireInventory && page.InventoryMissing {
			return domain.UpstreamError("source asset page is missing its item list", nil)
		}
		for _, asset := range page.Items {
			if err := visit(asset); err != nil {
				return err
			}
		}
		token = page.ContinuationToken
		if token == "" {
			return nil
		}
		if _, repeated := tokens[token]; repeated {
			return domain.UpstreamError("source inventory repeated a continuation token", nil)
		}
		tokens[token] = struct{}{}
	}
	return domain.UpstreamError("source inventory exceeded the verification page limit", nil)
}

func migrationChecksum(remote spi.RemoteAsset, local domain.Asset) (algorithm, want, got string) {
	switch {
	case remote.SHA256 != "":
		return "sha256", remote.SHA256, local.SHA256
	case remote.SHA1 != "":
		return "sha1", remote.SHA1, local.SHA1
	case remote.MD5 != "":
		return "md5", remote.MD5, local.MD5
	default:
		return "size", strconv.FormatInt(remote.SizeBytes, 10), strconv.FormatInt(local.SizeBytes, 10)
	}
}

func (k *Kernel) verifyShadowRead(ctx context.Context, driver spi.MigrationSourceDriver, source domain.MigrationSource, target domain.Repository, candidate shadowReadCandidate) string {
	remote, _, err := driver.DownloadAsset(ctx, source, candidate.remote)
	if err != nil {
		return "could not download source asset"
	}
	want, remoteBytes, reason := shadowDigest(remote)
	if reason != "" {
		return "source asset: " + reason
	}
	_, local, err := k.GetAsset(spi.WithInternalAssetRead(ctx), target, candidate.path)
	if err != nil {
		return "could not open target asset"
	}
	got, localBytes, reason := shadowDigest(local)
	if reason != "" {
		return "target asset: " + reason
	}
	if want != got || remoteBytes != localBytes {
		return "live SHA-256 or byte length differs"
	}
	return ""
}

func shadowDigest(body io.ReadCloser) ([sha256.Size]byte, int64, string) {
	defer body.Close()
	hash := sha256.New()
	size, err := io.Copy(hash, io.LimitReader(body, maxShadowReadBytes+1))
	if err != nil {
		return [sha256.Size]byte{}, size, "could not read the stream"
	}
	if size > maxShadowReadBytes {
		return [sha256.Size]byte{}, size, "exceeds the 64 MiB shadow-read limit"
	}
	return [sha256.Size]byte(hash.Sum(nil)), size, ""
}
