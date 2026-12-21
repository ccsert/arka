package core

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type CreateMigrationSourceInput struct {
	Name        string
	Driver      string
	BaseURL     string
	Username    string
	Password    string
	BearerToken string
}

func (k *Kernel) CreateMigrationSource(ctx context.Context, actor domain.Principal, in CreateMigrationSourceInput) (domain.MigrationSource, error) {
	if err := auth.RequireAdmin(actor); err != nil {
		return domain.MigrationSource{}, err
	}
	if strings.TrimSpace(in.Name) == "" || strings.TrimSpace(in.BaseURL) == "" {
		return domain.MigrationSource{}, domain.InvalidInput("name and baseUrl are required")
	}
	if in.Driver == "" {
		in.Driver = "nexus3"
	}
	if _, ok := k.migrationDrivers.Get(in.Driver); !ok {
		return domain.MigrationSource{}, domain.InvalidInput(fmt.Sprintf("unsupported migration driver %q", in.Driver))
	}
	src, err := k.store.CreateMigrationSource(ctx, domain.MigrationSource{
		ID:          domain.NewMigrationSourceID(),
		Name:        strings.TrimSpace(in.Name),
		Driver:      in.Driver,
		BaseURL:     strings.TrimRight(strings.TrimSpace(in.BaseURL), "/"),
		Username:    strings.TrimSpace(in.Username),
		Password:    in.Password,
		BearerToken: in.BearerToken,
	})
	if err != nil {
		return domain.MigrationSource{}, err
	}
	k.emit(ctx, actor, "migration_source.create", "migration_source", src.ID.String(), "success", map[string]string{
		"name":   src.Name,
		"driver": src.Driver,
	})
	return src, nil
}

func (k *Kernel) DiscoverMigrationSource(ctx context.Context, actor domain.Principal, sourceID domain.MigrationSourceID) ([]spi.RemoteRepository, error) {
	if err := auth.RequireAdmin(actor); err != nil {
		return nil, err
	}
	src, err := k.store.GetMigrationSource(ctx, sourceID)
	if err != nil {
		return nil, err
	}
	drv, ok := k.migrationDrivers.Get(src.Driver)
	if !ok {
		return nil, domain.InvalidState("migration driver not registered: " + src.Driver)
	}
	repos, err := drv.ListRepositories(ctx, src)
	if err != nil {
		return nil, err
	}
	// Mark whether each discovered repository's normalized format is registered in Arka.
	for i := range repos {
		if repos[i].Format == "" {
			repos[i].Supported = false
			if repos[i].Unsupported == "" {
				repos[i].Unsupported = fmt.Sprintf("format %q is not yet mapped", repos[i].RawFormat)
			}
			continue
		}
		if _, registered := k.formats.Get(repos[i].Format); registered {
			repos[i].Supported = true
		} else {
			repos[i].Supported = false
			repos[i].Unsupported = fmt.Sprintf("format %q driver not enabled in this Arka instance", repos[i].Format)
		}
	}
	return repos, nil
}

func (k *Kernel) PreflightMigrationSource(ctx context.Context, actor domain.Principal, sourceID domain.MigrationSourceID) (spi.MigrationPreflightReport, error) {
	if err := auth.RequireAdmin(actor); err != nil {
		return spi.MigrationPreflightReport{}, err
	}
	source, err := k.store.GetMigrationSource(ctx, sourceID)
	if err != nil {
		return spi.MigrationPreflightReport{}, err
	}
	if k.migrationDrivers == nil {
		return spi.MigrationPreflightReport{}, domain.InvalidState("migration drivers unavailable")
	}
	driver, ok := k.migrationDrivers.Get(source.Driver)
	if !ok {
		return spi.MigrationPreflightReport{}, domain.InvalidState("migration driver unavailable")
	}
	preflight, ok := driver.(spi.MigrationPreflightDriver)
	if !ok {
		return spi.MigrationPreflightReport{}, domain.InvalidState("migration driver does not support preflight")
	}
	report, err := preflight.Preflight(ctx, source)
	if err != nil {
		return spi.MigrationPreflightReport{}, err
	}
	report.SupportedCount, report.UnsupportedCount = 0, 0
	for i := range report.Repositories {
		repo := &report.Repositories[i]
		_, repo.Supported = k.formats.Get(repo.Format)
		if repo.Supported {
			report.SupportedCount++
		} else {
			report.UnsupportedCount++
		}
	}
	return report, nil
}

type StartMigrationJobInput struct {
	SourceID       domain.MigrationSourceID
	SourceRepoName string
	TargetRepoID   domain.RepoID
	DryRun         bool
	Cutover        bool
	Since          *time.Time
}

func (k *Kernel) StartMigrationJob(ctx context.Context, actor domain.Principal, in StartMigrationJobInput) (domain.MigrationJob, error) {
	if err := auth.RequireAdmin(actor); err != nil {
		return domain.MigrationJob{}, err
	}
	src, err := k.store.GetMigrationSource(ctx, in.SourceID)
	if err != nil {
		return domain.MigrationJob{}, err
	}
	target, err := k.store.GetRepository(ctx, in.TargetRepoID)
	if err != nil {
		return domain.MigrationJob{}, err
	}
	if k.migrationDrivers == nil {
		return domain.MigrationJob{}, domain.InvalidState("migration source drivers unavailable")
	}
	driver, ok := k.migrationDrivers.Get(src.Driver)
	if !ok {
		return domain.MigrationJob{}, domain.InvalidState("migration source driver unavailable")
	}
	sourceRepo := strings.TrimSpace(in.SourceRepoName)
	if err := checkMigrationTargetVisibility(ctx, driver, src, sourceRepo, target); err != nil {
		return domain.MigrationJob{}, err
	}
	var checkpoint string
	if in.Since != nil {
		if _, ok := driver.(spi.MigrationIncrementalDriver); !ok || in.Cutover || in.Since.IsZero() {
			return domain.MigrationJob{}, domain.InvalidInput("since requires an incremental migration source and a valid timestamp")
		}
		checkpoint = migrationCheckpoint("", in.Since)
	}
	if in.Cutover {
		if _, ok := k.formats.Get(target.Format); !ok {
			return domain.MigrationJob{}, domain.UnsupportedFormat(target.Format)
		}
		job := domain.MigrationJob{
			ID: domain.NewMigrationJobID(), SourceID: src.ID, TargetRepoID: target.ID,
			SourceRepoName: sourceRepo, DryRun: in.DryRun, Status: domain.MigrationStatusPending,
		}
		return k.enqueueCutover(ctx, actor, src, target, job, spi.MigrationCutoverOptions{Mode: "initial"})
	}
	if target.Type != domain.RepoTypeHosted {
		return domain.MigrationJob{}, domain.InvalidInput("migration target repository must be of type hosted")
	}
	if _, ok := k.formats.Get(target.Format); !ok {
		return domain.MigrationJob{}, domain.UnsupportedFormat(target.Format)
	}

	job, err := k.queueMigrationJob(ctx, actor, domain.MigrationJob{
		ID:                domain.NewMigrationJobID(),
		SourceID:          src.ID,
		SourceRepoName:    sourceRepo,
		TargetRepoID:      target.ID,
		Status:            domain.MigrationStatusPending,
		DryRun:            in.DryRun,
		ContinuationToken: checkpoint,
	}, false)
	if err != nil {
		return domain.MigrationJob{}, err
	}

	k.emit(ctx, actor, "migration_job.start", "migration_job", job.ID.String(), "success", struct {
		SourceRepo string `json:"sourceRepo"`
		TargetRepo string `json:"targetRepo"`
		DryRun     bool   `json:"dryRun"`
	}{
		SourceRepo: job.SourceRepoName,
		TargetRepo: target.Name,
		DryRun:     job.DryRun,
	}, target)

	k.launchLocalMigration(actor, src, target, job)

	return job, nil
}

func validateMigrationVisibility(remote spi.RemoteRepository, targetName string, anonymousRead bool) error {
	if anonymousRead && remote.Public != nil && !*remote.Public {
		return domain.Conflict(fmt.Sprintf("private source repository %q cannot use target %q with anonymous read enabled", remote.Name, targetName))
	}
	return nil
}

func checkMigrationTargetVisibility(ctx context.Context, driver spi.MigrationSourceDriver, src domain.MigrationSource, name string, target domain.Repository) error {
	if !target.AnonymousRead {
		return nil
	}
	repositories, err := driver.ListRepositories(ctx, src)
	if err != nil {
		return err
	}
	found := false
	for _, remote := range repositories {
		if remote.Name == name {
			found = true
			if err := validateMigrationVisibility(remote, target.Name, target.AnonymousRead); err != nil {
				return err
			}
		}
	}
	if found {
		return nil
	}
	return domain.NotFound("migration source repository is unavailable for visibility verification")
}

func (k *Kernel) runMigrationJob(ctx context.Context, actor domain.Principal, src domain.MigrationSource, target domain.Repository, job domain.MigrationJob) {
	now := time.Now().UTC()
	if job.StartedAt == nil {
		job.StartedAt = &now
	}
	job.CompletedAt = nil
	job.Status = domain.MigrationStatusRunning
	if err := k.store.UpdateMigrationJob(ctx, job); err != nil {
		return
	}

	drv, ok := k.migrationDrivers.Get(src.Driver)
	if !ok {
		k.failMigrationJob(ctx, &job, fmt.Sprintf("migration driver %q unavailable", src.Driver))
		return
	}
	// A queued job must recheck the current target before opening source assets.
	currentTarget, err := k.store.GetRepository(ctx, target.ID)
	if err == nil {
		err = checkMigrationTargetVisibility(ctx, drv, src, job.SourceRepoName, currentTarget)
	}
	if err != nil {
		k.failMigrationJob(ctx, &job, err.Error())
		return
	}
	fmtDrv, ok := k.formats.Get(target.Format)
	if !ok {
		k.failMigrationJob(ctx, &job, fmt.Sprintf("format driver %q unavailable", target.Format))
		return
	}

	var checksumIndex migrationChecksumIndex
	token, since := splitMigrationCheckpoint(drv, job.ContinuationToken)
	seenTokens := map[string]struct{}{token: {}}
	_, hasPlanner := fmtDrv.(spi.MigrationImportPlanner)
	for {

		if ctx.Err() != nil {
			if k.jobEnqueuer == nil {
				job.Status = domain.MigrationStatusCanceled
				doneAt := time.Now().UTC()
				job.CompletedAt = &doneAt
				saveCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = k.store.UpdateMigrationJob(saveCtx, job)
			}
			return
		}

		page, err := listMigrationAssets(ctx, drv, src, job.SourceRepoName, token, since)
		if err != nil {
			k.failMigrationJob(ctx, &job, err.Error())
			return
		}

		plans, existing, err := k.planMigrationPage(ctx, fmtDrv, target.ID, page.Items)
		if err != nil {
			k.failMigrationJob(ctx, &job, err.Error())
			return
		}
		importCtx := auth.WithAssetOrigin(auth.WithPrincipal(ctx, actor), "migration")
		inventory := &migrationPageInventory{repo: target.ID, assets: existing}
		if existing != nil {
			importCtx = context.WithValue(importCtx, migrationInventoryKey{}, inventory)
		}
		for i := 0; i < len(page.Items); i++ {
			remote := page.Items[i]
			if ctx.Err() != nil {
				break
			}
			if hasPlanner && existing != nil && !job.DryRun && target.QuotaBytes == 0 {
				n := contentAddressedRun(page.Items[i:], plans[i:], inventory)
				if n > 1 {
					results := parallelMigrationImports(importCtx, n, func(j int) migrationImportResult {
						return k.importMigrationAsset(importCtx, drv, fmtDrv, src, job.SourceRepoName, target, page.Items[i+j], plans[i+j].plan.TargetPath)
					})
					if ctx.Err() != nil {
						break
					}
					var failedCopy bool
					for _, result := range results {
						result.record(&job, checksumIndex)
						failedCopy = failedCopy || result.copyFailed
					}
					job.TotalDiscovered += int64(n)
					if failedCopy {
						k.failMigrationJob(ctx, &job, job.LastError)
						return
					}
					i += n - 1
					continue
				}
			}
			job.TotalDiscovered++
			plan, pathErr := plans[i].plan, plans[i].err
			if pathErr != nil {
				if hasPlanner {
					job.FailedCount++
					job.LastError = fmt.Sprintf("plan %s: %v", remote.Path, pathErr)
				} else {
					job.SkippedCount++
				}
				continue
			}
			if plan.SkipGenerated {
				job.SkippedCount++
				continue
			}

			targetPath := plan.TargetPath
			checksum := remoteChecksumKey(remote)
			if targetPath == "" {
				targetPath, _, pathErr = fmtDrv.ParsePath(remote.Path)
				if pathErr != nil {
					job.SkippedCount++
					continue
				}
				// Only formats with content-derived paths need the repository-wide index.
				if checksum.value != "" && checksumIndex == nil {
					checksumIndex = make(migrationChecksumIndex)
					count := 0
					err := k.WalkRepositoryAssets(ctx, target.ID, "", func(asset domain.Asset) error {
						count++
						if count > maxMigrationChecksumAssets {
							return domain.InvalidState("target inventory exceeds the migration checksum index limit")
						}
						checksumIndex.add(asset)
						return nil
					})
					if err != nil {
						k.failMigrationJob(ctx, &job, err.Error())
						return
					}
				}
				if len(checksumIndex[checksum]) > 0 {
					job.SkippedCount++
					continue
				}
			} else if checksum.value != "" {
				asset, found := inventory.lookup(targetPath)
				if existing == nil {
					var lookupErr error
					asset, lookupErr = k.store.GetAssetByPath(ctx, target.ID, targetPath)
					if lookupErr != nil && !domain.IsCode(lookupErr, domain.ErrCodeNotFound) {
						k.failMigrationJob(ctx, &job, lookupErr.Error())
						return
					}
					found = lookupErr == nil
				}
				if found {
					_, want, got := migrationChecksum(remote, asset)
					if strings.EqualFold(want, got) {
						job.SkippedCount++
						continue
					}
				}
			}

			if job.DryRun {
				job.ImportedCount++
				job.BytesTransferred += remote.SizeBytes
				continue
			}

			result := k.importMigrationAsset(importCtx, drv, fmtDrv, src, job.SourceRepoName, target, remote, targetPath)
			result.record(&job, checksumIndex)
			if result.copyFailed && ctx.Err() == nil {
				k.failMigrationJob(ctx, &job, job.LastError)
				return
			}
		}

		if ctx.Err() != nil {
			continue
		}
		if next := page.ContinuationToken; next != "" {
			if _, repeated := seenTokens[next]; repeated {
				k.failMigrationJob(ctx, &job, "source inventory repeated a continuation token")
				return
			}
			if len(seenTokens) >= maxVerificationPages {
				k.failMigrationJob(ctx, &job, "source inventory exceeded the migration page limit")
				return
			}
			seenTokens[next] = struct{}{}
		}
		job.ContinuationToken = migrationCheckpoint(page.ContinuationToken, since)
		if err := k.store.UpdateMigrationJob(ctx, job); err != nil {
			return
		}

		if page.ContinuationToken == "" {
			break
		}
		token = page.ContinuationToken
	}

	if job.ImportedCount > 0 && !job.DryRun {
		if _, ok := fmtDrv.(spi.RepositoryReindexer); ok {
			if _, err := k.reindexRepository(spi.WithMigrationReindex(ctx), actor, target, fmtDrv); err != nil {
				k.failMigrationJob(ctx, &job, "reindex target repository: "+err.Error())
				return
			}
		}
	}

	doneAt := time.Now().UTC()
	job.CompletedAt = &doneAt
	if job.FailedCount > 0 {
		job.Status = domain.MigrationStatusFailed
	} else {
		job.Status = domain.MigrationStatusCompleted
	}
	_ = k.store.UpdateMigrationJob(ctx, job)
	k.emit(ctx, actor, "migration_job.complete", "migration_job", job.ID.String(), string(job.Status), map[string]int64{
		"discovered": job.TotalDiscovered,
		"imported":   job.ImportedCount,
		"skipped":    job.SkippedCount,
		"failed":     job.FailedCount,
	}, target)
}

func (k *Kernel) failMigrationJob(ctx context.Context, job *domain.MigrationJob, reason string) {
	now := time.Now().UTC()
	job.Status = domain.MigrationStatusFailed
	job.LastError = reason
	job.CompletedAt = &now
	_ = k.store.UpdateMigrationJob(ctx, *job)
}
