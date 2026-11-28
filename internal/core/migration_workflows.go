package core

import (
	"cmp"
	"context"
	"fmt"
	"slices"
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
	var defaultType domain.RepoType
	switch mode {
	case ProvisionModeHosted:
		defaultType = domain.RepoTypeHosted
	case ProvisionModePullThroughProxy:
		defaultType = domain.RepoTypeProxy
	case ProvisionModePreserveTopology:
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

	prefix := strings.TrimSpace(in.NamePrefix)
	cacheTTL := in.CacheTTLSeconds
	if cacheTTL <= 0 {
		cacheTTL = 3600
	}

	res := ProvisionFromSourceResult{
		SourceID:   src.ID,
		SourceName: src.Name,
		Mode:       mode,
		DryRun:     in.DryRun,
		Items:      make([]ProvisionedRepository, 0, len(discovered)),
	}

	preserve := mode == ProvisionModePreserveTopology
	planned := make(map[string]domain.Repository)
	if preserve {
		// Stable ordering puts hosted and proxy repositories ahead of their groups.
		order := func(repo spi.RemoteRepository) int {
			if repo.Type == string(domain.RepoTypeGroup) {
				return 1
			}
			return 0
		}
		slices.SortStableFunc(discovered, func(a, b spi.RemoteRepository) int { return cmp.Compare(order(a), order(b)) })
	}

	for _, remote := range discovered {
		if len(nameFilter) > 0 {
			if _, ok := nameFilter[remote.Name]; !ok {
				continue
			}
		}

		targetType := defaultType
		if preserve {
			targetType = domain.RepoType(remote.Type)
		}
		targetName := prefix + remote.Name
		item := ProvisionedRepository{
			SourceRepoName: remote.Name,
			TargetRepoName: targetName,
			Format:         remote.Format,
			RawFormat:      remote.RawFormat,
			RepoType:       targetType,
		}

		if !remote.Supported {
			item.Outcome = "unsupported"
			item.Reason = remote.Unsupported
			if item.Reason == "" {
				item.Reason = fmt.Sprintf("format %q is not supported", remote.RawFormat)
			}
			res.Unsupported++
			res.Items = append(res.Items, item)
			continue
		}

		driver, ok := k.formats.Get(remote.Format)
		if !ok {
			item.Outcome = "unsupported"
			item.Reason = fmt.Sprintf("format %q driver not enabled", remote.Format)
			res.Unsupported++
			res.Items = append(res.Items, item)
			continue
		}
		caps := driver.Descriptor().Capabilities
		if !((targetType == domain.RepoTypeHosted && caps.Hosted) ||
			(targetType == domain.RepoTypeProxy && caps.Proxy) ||
			(targetType == domain.RepoTypeGroup && caps.Group)) {
			item.Outcome = "unsupported"
			item.Reason = fmt.Sprintf("format %q does not support repository type %q", remote.Format, targetType)
			res.Unsupported++
			res.Items = append(res.Items, item)
			continue
		}

		existing, getErr := k.store.GetRepositoryByName(ctx, targetName)
		if getErr == nil {
			recordProvisionExisting(&res, &item, existing, preserve)
			res.Items = append(res.Items, item)
			continue
		}
		if !domain.IsCode(getErr, domain.ErrCodeNotFound) {
			return ProvisionFromSourceResult{}, getErr
		}

		if !validRepoNameRe.MatchString(targetName) {
			item.Outcome = "failed"
			item.Reason = "repository name must match ^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$"
			res.Failed++
			res.Items = append(res.Items, item)
			continue
		}

		var upstream *domain.UpstreamConfig
		description := fmt.Sprintf("Provisioned from migration source %s (%s)", src.Name, remote.Name)
		if mode == ProvisionModePullThroughProxy {
			upstreamURL := strings.TrimRight(strings.TrimSpace(remote.URL), "/")
			if upstreamURL == "" && strings.TrimSpace(src.BaseURL) != "" {
				upstreamURL = strings.TrimRight(strings.TrimSpace(src.BaseURL), "/") + "/repository/" + remote.Name
			}
			if upstreamURL == "" {
				item.Outcome = "failed"
				item.Reason = "remote repository missing upstream URL"
				res.Failed++
				res.Items = append(res.Items, item)
				continue
			}
			item.UpstreamURL = upstreamURL
			description = fmt.Sprintf("Pull-through migration proxy for %s (%s)", src.Name, remote.Name)
			upstream = &domain.UpstreamConfig{
				URL:                upstreamURL,
				Username:           src.Username,
				Password:           src.Password,
				BearerToken:        src.BearerToken,
				CacheTTLSeconds:    cacheTTL,
				PullThroughPersist: true,
			}
		}

		var members []domain.RepoID
		if preserve && targetType == domain.RepoTypeProxy {
			item.UpstreamURL = remote.UpstreamURL
			if strings.TrimSpace(item.UpstreamURL) == "" {
				item.Outcome, item.Reason = "failed", "source proxy settings do not include an upstream URL"
				res.Failed++
				res.Items = append(res.Items, item)
				continue
			}
			upstream = &domain.UpstreamConfig{URL: item.UpstreamURL, CacheTTLSeconds: cacheTTL}
		}
		if preserve && targetType == domain.RepoTypeGroup {
			var err error
			members, err = k.provisionGroupMembers(ctx, prefix, remote, planned)
			if err != nil {
				if !domain.IsCode(err, domain.ErrCodeInvalidInput) {
					return ProvisionFromSourceResult{}, err
				}
				item.Outcome, item.Reason = "failed", err.Error()
				res.Failed++
				res.Items = append(res.Items, item)
				continue
			}
		}

		if in.DryRun {
			if preserve {
				planned[targetName] = domain.Repository{Name: targetName, Format: remote.Format, Type: targetType}
			}
			item.Outcome = "planned"
			res.Planned++
			res.Items = append(res.Items, item)
			continue
		}

		created, createErr := k.CreateRepository(ctx, actor, CreateRepositoryInput{
			Name:          targetName,
			Format:        remote.Format,
			Type:          targetType,
			PoolID:        in.PoolID,
			Description:   description,
			AnonymousRead: in.AnonymousRead,
			Upstream:      upstream,
			MemberIDs:     members,
		})
		if createErr != nil {
			if domain.IsCode(createErr, domain.ErrCodeConflict) {
				if raced, lookupErr := k.store.GetRepositoryByName(ctx, targetName); lookupErr == nil {
					recordProvisionExisting(&res, &item, raced, preserve)
					res.Items = append(res.Items, item)
					continue
				}
			}
			item.Outcome = "failed"
			item.Reason = createErr.Error()
			res.Failed++
			res.Items = append(res.Items, item)
			continue
		}

		item.Outcome = "created"
		item.RepoID = created.ID
		item.RepoType = created.Type
		res.Created++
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

func recordProvisionExisting(result *ProvisionFromSourceResult, item *ProvisionedRepository, existing domain.Repository, preserve bool) {
	if preserve && (existing.Format != item.Format || existing.Type != item.RepoType) {
		item.Outcome, item.Reason = "failed", "existing repository has a different format or type"
		result.Failed++
		return
	}
	item.Outcome = "skipped_existing"
	item.RepoID = existing.ID
	item.RepoType = existing.Type
	item.Reason = "repository already exists"
	result.Skipped++
}

func (k *Kernel) provisionGroupMembers(ctx context.Context, prefix string, remote spi.RemoteRepository, planned map[string]domain.Repository) ([]domain.RepoID, error) {
	if remote.MemberNames == nil {
		return nil, domain.InvalidInput("source group settings do not include member names")
	}
	var members []domain.RepoID
	seen := make(map[string]struct{}, len(remote.MemberNames))
	for _, member := range remote.MemberNames {
		if _, duplicate := seen[member]; duplicate {
			return nil, domain.InvalidInput(fmt.Sprintf("duplicate group member %q", member))
		}
		seen[member] = struct{}{}
		name := prefix + member
		repo, ok := planned[name]
		if !ok {
			var err error
			repo, err = k.store.GetRepositoryByName(ctx, name)
			if domain.IsCode(err, domain.ErrCodeNotFound) {
				return nil, domain.InvalidInput(fmt.Sprintf("group member %q has no local repository", name))
			}
			if err != nil {
				return nil, err
			}
		}
		if repo.Format != remote.Format || (repo.Type != domain.RepoTypeHosted && repo.Type != domain.RepoTypeProxy) {
			return nil, domain.InvalidInput(fmt.Sprintf("group member %q must be hosted or proxy with format %q", name, remote.Format))
		}
		members = append(members, repo.ID)
	}
	return members, nil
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
	if job.Status != domain.MigrationStatusFailed && job.Status != domain.MigrationStatusCanceled {
		return domain.MigrationJob{}, domain.InvalidState(fmt.Sprintf("migration job %s has status %q; only failed or canceled jobs can be resumed", job.ID, job.Status))
	}

	src, err := k.store.GetMigrationSource(ctx, job.SourceID)
	if err != nil {
		return domain.MigrationJob{}, err
	}
	if _, ok := k.migrationDrivers.Get(src.Driver); !ok {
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

	previousStatus := job.Status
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
	})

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
	})

	return promoted, nil
}
