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
			repos[i].Unsupported = fmt.Sprintf("format %q is not yet mapped", repos[i].RawFormat)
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

type StartMigrationJobInput struct {
	SourceID       domain.MigrationSourceID
	SourceRepoName string
	TargetRepoID   domain.RepoID
	DryRun         bool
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
	if target.Type != domain.RepoTypeHosted {
		return domain.MigrationJob{}, domain.InvalidInput("migration target repository must be of type hosted")
	}
	if _, ok := k.formats.Get(target.Format); !ok {
		return domain.MigrationJob{}, domain.UnsupportedFormat(target.Format)
	}

	job, err := k.queueMigrationJob(ctx, actor, domain.MigrationJob{
		ID:             domain.NewMigrationJobID(),
		SourceID:       src.ID,
		SourceRepoName: strings.TrimSpace(in.SourceRepoName),
		TargetRepoID:   target.ID,
		Status:         domain.MigrationStatusPending,
		DryRun:         in.DryRun,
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
	})

	k.launchLocalMigration(actor, src, target, job)

	return job, nil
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
	fmtDrv, ok := k.formats.Get(target.Format)
	if !ok {
		k.failMigrationJob(ctx, &job, fmt.Sprintf("format driver %q unavailable", target.Format))
		return
	}

	token := job.ContinuationToken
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

		page, err := drv.ListAssets(ctx, src, job.SourceRepoName, token)
		if err != nil {
			k.failMigrationJob(ctx, &job, err.Error())
			return
		}

		for _, remote := range page.Items {
			if ctx.Err() != nil {
				break
			}
			job.TotalDiscovered++
			cleanPath, _, pathErr := fmtDrv.ParsePath(remote.Path)
			if pathErr != nil {
				job.SkippedCount++
				continue
			}

			// Skip identical already-imported assets by path + sha256 (idempotent incremental sync!).
			if existing, err := k.store.GetAssetByPath(ctx, target.ID, cleanPath); err == nil {
				if remote.SHA256 == "" || strings.EqualFold(existing.SHA256, remote.SHA256) {
					job.SkippedCount++
					continue
				}
			}

			if job.DryRun {
				job.ImportedCount++
				job.BytesTransferred += remote.SizeBytes
				continue
			}

			body, contentType, dlErr := drv.DownloadAsset(ctx, src, remote)
			if dlErr != nil {
				job.FailedCount++
				job.LastError = fmt.Sprintf("download %s: %v", remote.Path, dlErr)
				continue
			}
			if contentType == "" {
				contentType = remote.ContentType
			}
			asset, impErr := fmtDrv.ImportAsset(ctx, k, target, cleanPath, contentType, body, remote.SHA256)
			_ = body.Close()
			if impErr != nil {
				job.FailedCount++
				job.LastError = fmt.Sprintf("import %s: %v", remote.Path, impErr)
				continue
			}
			job.ImportedCount++
			job.BytesTransferred += asset.SizeBytes
		}

		if ctx.Err() != nil {
			continue
		}
		job.ContinuationToken = page.ContinuationToken
		if err := k.store.UpdateMigrationJob(ctx, job); err != nil {
			return
		}

		if page.ContinuationToken == "" {
			break
		}
		token = page.ContinuationToken
	}

	doneAt := time.Now().UTC()
	job.CompletedAt = &doneAt
	if job.FailedCount > 0 && job.ImportedCount == 0 {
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
	})
}

func (k *Kernel) failMigrationJob(ctx context.Context, job *domain.MigrationJob, reason string) {
	now := time.Now().UTC()
	job.Status = domain.MigrationStatusFailed
	job.LastError = reason
	job.CompletedAt = &now
	_ = k.store.UpdateMigrationJob(ctx, *job)
}
