package core

import (
	"context"
	"fmt"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const (
	ProvisionModeHosted           = "hosted"
	ProvisionModePullThroughProxy = "pull_through_proxy"
	ProvisionModePreserveTopology = "preserve_topology"
)

// ProvisionFromSourceInput configures batch repository provisioning from a discovered migration source.
type ProvisionFromSourceInput struct {
	SourceID        domain.MigrationSourceID
	Mode            string
	RepoNames       []string
	NamePrefix      string
	PoolID          domain.PoolID
	AnonymousRead   bool
	CacheTTLSeconds int
	DryRun          bool
}

// ProvisionedRepository records the planned or executed outcome for a single remote repository.
type ProvisionedRepository struct {
	SourceRepoName string
	TargetRepoName string
	Format         string
	RawFormat      string
	RepoType       domain.RepoType
	UpstreamURL    string
	Outcome        string // "created", "planned", "skipped_existing", "unsupported", "failed"
	RepoID         domain.RepoID
	Reason         string
	memberNames    []string
}

// ProvisionFromSourceResult summarizes a batch repository provisioning run or dry-run plan.
type ProvisionFromSourceResult struct {
	SourceID    domain.MigrationSourceID
	SourceName  string
	Mode        string
	DryRun      bool
	Created     int
	Planned     int
	Skipped     int
	Unsupported int
	Failed      int
	Items       []ProvisionedRepository
}

type migrationProvisionAuditDetail struct {
	SourceName  string `json:"sourceName"`
	Mode        string `json:"mode"`
	DryRun      bool   `json:"dryRun"`
	Created     int    `json:"created"`
	Planned     int    `json:"planned"`
	Skipped     int    `json:"skipped"`
	Unsupported int    `json:"unsupported"`
	Failed      int    `json:"failed"`
}

type migrationJobResumeAuditDetail struct {
	SourceRepo        string `json:"sourceRepo"`
	TargetRepo        string `json:"targetRepo"`
	PreviousStatus    string `json:"previousStatus"`
	ContinuationToken string `json:"continuationToken,omitempty"`
	DryRun            bool   `json:"dryRun"`
}

type repositoryPromoteAuditDetail struct {
	Name               string `json:"name"`
	Format             string `json:"format"`
	PreviousType       string `json:"previousType"`
	NewType            string `json:"newType"`
	PreviousUpstream   string `json:"previousUpstream,omitempty"`
	PullThroughPersist bool   `json:"pullThroughPersist"`
}

// ProvisionFromMigrationSource discovers repositories on an external migration source (e.g. Nexus 3)
// and creates matching local hosted repositories or zero-downtime pull-through proxy repositories.
func (k *Kernel) ProvisionFromMigrationSource(ctx context.Context, actor domain.Principal, in ProvisionFromSourceInput) (ProvisionFromSourceResult, error) {
	if err := auth.RequireAdmin(actor); err != nil {
		return ProvisionFromSourceResult{}, err
	}

	mode := strings.TrimSpace(in.Mode)
	if mode == "" {
		mode = ProvisionModeHosted
	}
	switch mode {
	case ProvisionModeHosted, ProvisionModePullThroughProxy, ProvisionModePreserveTopology:
	default:
		return ProvisionFromSourceResult{}, domain.InvalidInput(fmt.Sprintf("invalid provision mode %q: must be %q, %q or %q", mode, ProvisionModeHosted, ProvisionModePullThroughProxy, ProvisionModePreserveTopology))
	}

	discovered, err := k.DiscoverMigrationSource(ctx, actor, in.SourceID)
	if err != nil {
		return ProvisionFromSourceResult{}, err
	}
	src, err := k.store.GetMigrationSource(ctx, in.SourceID)
	if err != nil {
		return ProvisionFromSourceResult{}, err
	}

	nameFilter := make(map[string]struct{}, len(in.RepoNames))
	for _, raw := range in.RepoNames {
		if trimmed := strings.TrimSpace(raw); trimmed != "" {
			nameFilter[trimmed] = struct{}{}
		}
	}

	in.Mode = mode
	in.NamePrefix = strings.TrimSpace(in.NamePrefix)
	if in.CacheTTLSeconds <= 0 {
		in.CacheTTLSeconds = 3600
	}

	res := ProvisionFromSourceResult{
		SourceID:   src.ID,
		SourceName: src.Name,
		Mode:       mode,
		DryRun:     in.DryRun,
		Items:      make([]ProvisionedRepository, 0, len(discovered)),
	}

	preserve := mode == ProvisionModePreserveTopology
	steps := migrationProvisionOrder(discovered, nameFilter, preserve)
	if err := k.validateProvisionBatchVisibility(ctx, in, steps); err != nil {
		return ProvisionFromSourceResult{}, err
	}
	results := make(map[string]ProvisionedRepository)
	for _, step := range steps {
		item, err := k.provisionMigrationRepository(ctx, actor, src, in, step, results)
		if err != nil {
			return ProvisionFromSourceResult{}, err
		}
		if preserve {
			results[item.SourceRepoName] = item
		}
		if !step.selected {
			continue
		}
		switch item.Outcome {
		case "created":
			res.Created++
		case "planned":
			res.Planned++
		case "skipped_existing":
			res.Skipped++
		case "unsupported":
			res.Unsupported++
		case "failed":
			res.Failed++
		}
		res.Items = append(res.Items, item)
	}

	k.emit(ctx, actor, "migration_source.provision", "migration_source", src.ID.String(), "success", migrationProvisionAuditDetail{
		SourceName:  src.Name,
		Mode:        mode,
		DryRun:      in.DryRun,
		Created:     res.Created,
		Planned:     res.Planned,
		Skipped:     res.Skipped,
		Unsupported: res.Unsupported,
		Failed:      res.Failed,
	})

	return res, nil
}

func (k *Kernel) validateProvisionBatchVisibility(ctx context.Context, in ProvisionFromSourceInput, steps []*migrationTopologyStep) error {
	for _, step := range steps {
		remote := step.remote
		if !remote.Supported || step.issue != "" || remote.Public == nil || *remote.Public {
			continue
		}
		driver, ok := k.formats.Get(remote.Format)
		if !ok {
			continue
		}
		targetType := domain.RepoTypeHosted
		switch in.Mode {
		case ProvisionModePullThroughProxy:
			targetType = domain.RepoTypeProxy
		case ProvisionModePreserveTopology:
			targetType = domain.RepoType(remote.Type)
		}
		caps := driver.Descriptor().Capabilities
		if !((targetType == domain.RepoTypeHosted && caps.Hosted) ||
			(targetType == domain.RepoTypeProxy && caps.Proxy) ||
			(targetType == domain.RepoTypeGroup && caps.Group)) {
			continue
		}
		targetName := in.NamePrefix + remote.Name
		existing, err := k.store.GetRepositoryByName(ctx, targetName)
		if err == nil {
			if err := validateMigrationVisibility(remote, existing.Name, existing.AnonymousRead); err != nil {
				return err
			}
			continue
		}
		if !domain.IsCode(err, domain.ErrCodeNotFound) {
			return err
		}
		if step.selected {
			if err := validateMigrationVisibility(remote, targetName, in.AnonymousRead); err != nil {
				return err
			}
		}
	}
	return nil
}

func (k *Kernel) provisionMigrationRepository(ctx context.Context, actor domain.Principal, src domain.MigrationSource, in ProvisionFromSourceInput,
	step *migrationTopologyStep, results map[string]ProvisionedRepository) (ProvisionedRepository, error) {
	remote := step.remote
	preserve := in.Mode == ProvisionModePreserveTopology
	targetType := domain.RepoTypeHosted
	switch in.Mode {
	case ProvisionModePullThroughProxy:
		targetType = domain.RepoTypeProxy
	case ProvisionModePreserveTopology:
		targetType = domain.RepoType(remote.Type)
	}
	targetName := in.NamePrefix + remote.Name
	item := ProvisionedRepository{
		SourceRepoName: remote.Name, TargetRepoName: targetName,
		Format: remote.Format, RawFormat: remote.RawFormat, RepoType: targetType, memberNames: remote.MemberNames,
	}
	if !remote.Supported {
		item.Outcome, item.Reason = "unsupported", remote.Unsupported
		if item.Reason == "" {
			item.Reason = fmt.Sprintf("format %q is not supported", remote.RawFormat)
		}
		return item, nil
	}
	driver, ok := k.formats.Get(remote.Format)
	if !ok {
		item.Outcome, item.Reason = "unsupported", fmt.Sprintf("format %q driver not enabled", remote.Format)
		return item, nil
	}
	caps := driver.Descriptor().Capabilities
	if !((targetType == domain.RepoTypeHosted && caps.Hosted) ||
		(targetType == domain.RepoTypeProxy && caps.Proxy) ||
		(targetType == domain.RepoTypeGroup && caps.Group)) {
		item.Outcome, item.Reason = "unsupported", fmt.Sprintf("format %q does not support repository type %q", remote.Format, targetType)
		return item, nil
	}

	if step.issue != "" {
		item.Outcome, item.Reason = "failed", step.issue
		return item, nil
	}

	var members []domain.RepoID
	if targetType == domain.RepoTypeGroup {
		var reason string
		members, reason = migrationGroupMembers(remote.MemberNames, results)
		if reason != "" {
			item.Outcome, item.Reason = "failed", reason
			return item, nil
		}
	}
	confirmDependencies := func() error {
		if targetType != domain.RepoTypeGroup {
			return nil
		}
		return k.verifyMigrationGroupDependencies(ctx, remote.MemberNames, results)
	}
	existing, err := k.store.GetRepositoryByName(ctx, targetName)
	if err == nil {
		if err := validateMigrationVisibility(remote, existing.Name, existing.AnonymousRead); err != nil {
			return ProvisionedRepository{}, err
		}
		k.recordProvisionExisting(ctx, &item, existing, preserve, members, results)
		return item, nil
	}
	if !domain.IsCode(err, domain.ErrCodeNotFound) {
		return ProvisionedRepository{}, err
	}
	if err := confirmDependencies(); err != nil {
		item.Outcome, item.Reason = "failed", err.Error()
		return item, nil
	}
	if !step.selected {
		item.Outcome, item.Reason = "failed", fmt.Sprintf("local repository %q is absent and the member was not selected for provisioning", targetName)
		return item, nil
	}
	if err := validateMigrationVisibility(remote, targetName, in.AnonymousRead); err != nil {
		return ProvisionedRepository{}, err
	}
	if !validRepoNameRe.MatchString(targetName) {
		item.Outcome, item.Reason = "failed", "repository name must match ^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$"
		return item, nil
	}

	var upstream *domain.UpstreamConfig
	description := fmt.Sprintf("Provisioned from migration source %s (%s)", src.Name, remote.Name)
	if in.Mode == ProvisionModePullThroughProxy {
		item.UpstreamURL = strings.TrimRight(strings.TrimSpace(remote.URL), "/")
		if item.UpstreamURL == "" && strings.TrimSpace(src.BaseURL) != "" {
			item.UpstreamURL = strings.TrimRight(strings.TrimSpace(src.BaseURL), "/") + "/repository/" + remote.Name
		}
		if item.UpstreamURL == "" {
			item.Outcome, item.Reason = "failed", "remote repository missing upstream URL"
			return item, nil
		}
		description = fmt.Sprintf("Pull-through migration proxy for %s (%s)", src.Name, remote.Name)
		upstream = &domain.UpstreamConfig{
			URL: item.UpstreamURL, Username: src.Username, Password: src.Password, BearerToken: src.BearerToken,
			CacheTTLSeconds: in.CacheTTLSeconds, PullThroughPersist: true,
		}
	}
	if preserve && targetType == domain.RepoTypeProxy {
		item.UpstreamURL = remote.UpstreamURL
		if strings.TrimSpace(item.UpstreamURL) == "" {
			item.Outcome, item.Reason = "failed", "source proxy settings do not include an upstream URL"
			return item, nil
		}
		upstream = &domain.UpstreamConfig{URL: item.UpstreamURL, CacheTTLSeconds: in.CacheTTLSeconds}
	}

	if in.DryRun {
		item.Outcome = "planned"
		return item, nil
	}
	created, err := k.CreateRepository(ctx, actor, CreateRepositoryInput{
		Name: targetName, Format: remote.Format, Type: targetType, PoolID: in.PoolID,
		Description: description, AnonymousRead: in.AnonymousRead,
		Upstream: upstream, MemberIDs: members,
	})
	if domain.IsCode(err, domain.ErrCodeConflict) {
		if raced, lookupErr := k.store.GetRepositoryByName(ctx, targetName); lookupErr == nil {
			if err := validateMigrationVisibility(remote, raced.Name, raced.AnonymousRead); err != nil {
				return ProvisionedRepository{}, err
			}
			k.recordProvisionExisting(ctx, &item, raced, preserve, members, results)
			return item, nil
		}
	}
	if err != nil {
		item.Outcome, item.Reason = "failed", err.Error()
		return item, nil
	}
	item.Outcome, item.RepoID, item.RepoType = "created", created.ID, created.Type
	if err := confirmDependencies(); err != nil {
		item.Outcome, item.Reason = "failed", err.Error()
	}
	return item, nil
}

// ResumeMigrationJob resumes a failed or canceled migration job from its saved continuation token
// while preserving previously recorded progress counters.
func (k *Kernel) ResumeMigrationJob(ctx context.Context, actor domain.Principal, jobID domain.MigrationJobID) (domain.MigrationJob, error) {
	if err := auth.RequireAdmin(actor); err != nil {
		return domain.MigrationJob{}, err
	}
	if store, ok := k.store.(spi.MigrationCutoverStore); ok {
		if _, err := store.MigrationCutover(ctx, jobID); err == nil {
			return domain.MigrationJob{}, domain.InvalidState("cutover jobs resume through sync or retry-failed")
		} else if !domain.IsCode(err, domain.ErrCodeNotFound) {
			return domain.MigrationJob{}, err
		}
	}

	job, err := k.store.GetMigrationJob(ctx, jobID)
	if err != nil {
		return domain.MigrationJob{}, err
	}
	legacyPartial := job.Status == domain.MigrationStatusCompleted && job.FailedCount > 0
	if job.Status != domain.MigrationStatusFailed && job.Status != domain.MigrationStatusCanceled && !legacyPartial {
		return domain.MigrationJob{}, domain.InvalidState(fmt.Sprintf("migration job %s has status %q and has no resumable failures", job.ID, job.Status))
	}

	src, err := k.store.GetMigrationSource(ctx, job.SourceID)
	if err != nil {
		return domain.MigrationJob{}, err
	}
	driver, ok := k.migrationDrivers.Get(src.Driver)
	if !ok {
		return domain.MigrationJob{}, domain.InvalidState("migration driver not registered: " + src.Driver)
	}
	target, err := k.store.GetRepository(ctx, job.TargetRepoID)
	if err != nil {
		return domain.MigrationJob{}, err
	}
	if target.Type != domain.RepoTypeHosted {
		return domain.MigrationJob{}, domain.InvalidState("migration target repository must be of type hosted")
	}
	if _, ok := k.formats.Get(target.Format); !ok {
		return domain.MigrationJob{}, domain.UnsupportedFormat(target.Format)
	}

	if err := checkMigrationTargetVisibility(ctx, driver, src, job.SourceRepoName, target); err != nil {
		return domain.MigrationJob{}, err
	}
	previousStatus := job.Status
	if _, since := splitMigrationCheckpoint(driver, job.ContinuationToken); job.FailedCount > 0 || (since != nil && job.Status == domain.MigrationStatusFailed) {
		job.ContinuationToken = migrationCheckpoint("", since)
		job.FailedCount = 0
	}
	job.Status = domain.MigrationStatusPending
	job.LastError = ""
	job.CompletedAt = nil

	job, err = k.queueMigrationJob(ctx, actor, job, true)
	if err != nil {
		return domain.MigrationJob{}, err
	}

	k.emit(ctx, actor, "migration_job.resume", "migration_job", job.ID.String(), "success", migrationJobResumeAuditDetail{
		SourceRepo:        job.SourceRepoName,
		TargetRepo:        target.Name,
		PreviousStatus:    string(previousStatus),
		ContinuationToken: job.ContinuationToken,
		DryRun:            job.DryRun,
	}, target)

	k.launchLocalMigration(actor, src, target, job)

	return job, nil
}

// PromoteProxyToHosted atomically cuts over a pull-through proxy repository into a standalone
// hosted repository, preserving all cached assets as durable local assets and clearing upstream config.
func (k *Kernel) PromoteProxyToHosted(ctx context.Context, actor domain.Principal, repoID domain.RepoID) (domain.Repository, error) {
	if err := auth.RequireAdmin(actor); err != nil {
		return domain.Repository{}, err
	}

	repo, err := k.store.GetRepository(ctx, repoID)
	if err != nil {
		return domain.Repository{}, err
	}
	if repo.Type != domain.RepoTypeProxy {
		return domain.Repository{}, domain.InvalidState(fmt.Sprintf("repository %q is type %q; only proxy repositories can be promoted to hosted", repo.Name, repo.Type))
	}
	if drv, ok := k.formats.Get(repo.Format); ok && !drv.Descriptor().Capabilities.Hosted {
		return domain.Repository{}, domain.InvalidState(fmt.Sprintf("format %q does not support hosted repositories", repo.Format))
	}

	var prevUpstream string
	var pullThroughPersist bool
	if repo.Upstream != nil {
		prevUpstream = repo.Upstream.URL
		pullThroughPersist = repo.Upstream.PullThroughPersist
	}

	promoted, err := k.store.PromoteRepositoryToHosted(ctx, repoID)
	if err != nil {
		return domain.Repository{}, err
	}

	k.emit(ctx, actor, "repository.promote", "repository", promoted.ID.String(), "success", repositoryPromoteAuditDetail{
		Name:               promoted.Name,
		Format:             promoted.Format,
		PreviousType:       string(domain.RepoTypeProxy),
		NewType:            string(promoted.Type),
		PreviousUpstream:   prevUpstream,
		PullThroughPersist: pullThroughPersist,
	}, promoted)

	return promoted, nil
}
