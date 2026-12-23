package webhooks

import (
	"encoding/json"

	"github.com/ccsert/arka/internal/spi"
)

type EventCatalogEntry struct {
	Action                   string
	Category                 string
	Description              string
	SupportsRepositoryFilter bool
	SupportsFormatFilter     bool
	ExampleDetail            json.RawMessage
}

// Catalog describes the event actions available to webhook receivers.
func Catalog() []EventCatalogEntry {
	const repo = "9f42835f-2161-4dde-9dcf-9f5e23077437"
	const target = "96ad5f63-d4b4-4c9e-a200-1bcfdfaa18ca"
	const path = "packages/example.tar"
	type assetDetail struct {
		RepoID  string `json:"repoId,omitempty"`
		Path    string `json:"path"`
		Reason  string `json:"reason,omitempty"`
		Mode    string `json:"mode,omitempty"`
		Scanner string `json:"scanner,omitempty"`
	}
	type propertyDetail struct {
		RepositoryID string `json:"repositoryId"`
		Mode         string `json:"mode"`
	}
	type buildDetail struct {
		BuildID       string   `json:"buildId"`
		Name          string   `json:"name"`
		Number        string   `json:"number"`
		Status        string   `json:"status"`
		ArtifactCount int      `json:"artifactCount"`
		RepositoryIDs []string `json:"repositoryIds"`
	}
	type promotionDetail struct {
		SourceRepositoryID string `json:"sourceRepositoryId"`
		TargetRepositoryID string `json:"targetRepositoryId"`
		PromotedCount      int    `json:"promotedCount"`
	}
	type deletedDetail struct {
		RepoID       string `json:"repoId"`
		Prefix       string `json:"prefix,omitempty"`
		DeletedCount int    `json:"deletedCount"`
		DeletedBytes int    `json:"deletedBytes"`
	}
	type nameDetail struct {
		Name string `json:"name"`
	}
	type repoDetail struct {
		RepoID string `json:"repoId"`
	}
	type jobDetail struct {
		TargetRepo string `json:"targetRepo"`
	}
	type quotaDetail struct {
		ProjectedBytes int64 `json:"projectedBytes"`
		QuotaBytes     int64 `json:"quotaBytes"`
	}
	var entries []EventCatalogEntry
	add := func(category, action, description string, scoped bool, example any) {
		detail, _ := json.Marshal(example)
		entries = append(entries, EventCatalogEntry{action, category, description, scoped, scoped, detail})
	}
	add("asset", "asset.published", "An asset was published or cached.", true, assetDetail{RepoID: repo, Path: path})
	add("asset", "asset.deleted", "An asset was deleted by path.", true, assetDetail{Path: path})
	add("asset", "asset.delete", "An asset was deleted from the catalog.", true, deletedDetail{RepoID: repo, DeletedCount: 1, DeletedBytes: 128})
	add("asset", "component.delete", "A component was deleted from the catalog.", true, deletedDetail{RepoID: repo, DeletedCount: 2, DeletedBytes: 256})
	add("asset", "asset.download.presign", "A download was redirected to a signed storage URL.", true, assetDetail{Path: path})
	add("asset", "asset.download.quarantined", "An asset download was denied by quarantine policy.", true, assetDetail{RepoID: repo, Path: path, Reason: "artifact quarantined"})
	add("asset", "asset.download.license_evaluated", "A download license policy was evaluated.", true, assetDetail{RepoID: repo, Path: path, Mode: "audit"})
	add("asset", "asset.properties.updated", "Asset properties were merged or replaced.", true, propertyDetail{repo, "merge"})
	add("asset", "asset.properties.deleted", "An asset property was deleted.", true, propertyDetail{repo, "delete"})
	add("build", "build.published", "A build and its artifact references were recorded.", true, buildDetail{
		"ba61df5b-1cd6-47ce-bee7-22d375bf7883", "example", "41", "success", 2, []string{repo, target},
	})
	add("build", "build.promoted", "A build was promoted to a target repository.", true, promotionDetail{repo, target, 2})
	add("repository", "repository.create", "A repository was created.", true, nameDetail{"packages"})
	add("repository", "repository.update", "Repository settings were updated.", true, nameDetail{"packages"})
	add("repository", "repository.delete", "A repository was deleted.", true, nil)
	add("repository", "repository.directory.delete", "A directory of repository assets was deleted.", true, deletedDetail{repo, "packages", 2, 256})
	add("repository", "repository.reindex", "Repository metadata was reindexed.", true, spi.ReindexResult{ArtifactsIndexed: 2, MetadataUpdated: 1})
	add("repository", "repository.promote", "A migration proxy repository became hosted.", true, struct {
		Name    string `json:"name"`
		NewType string `json:"newType"`
	}{"packages", "hosted"})
	add("repository", "repository.quota.warning", "A repository crossed its quota warning threshold.", true, quotaDetail{805, 1000})
	add("repository", "repository.quota.exceeded", "A write exceeded the repository quota.", true, quotaDetail{1010, 1000})
	add("repository", "repository.grant.upsert", "A repository grant was created or updated.", true, repoDetail{repo})
	add("repository", "repository.grant.delete", "A repository grant was deleted.", true, repoDetail{repo})
	add("repository", "repository.publish.login", "A package client authenticated to publish.", true, nil)
	add("security", "security.scan.completed", "An asset vulnerability scan completed.", true, assetDetail{RepoID: repo, Path: path, Scanner: "builtin"})
	add("maintenance", "retention.blocked", "Daily cleanup exceeded a deletion limit. No files were deleted.", true, spi.RetentionBlockedEvent{PlanID: target, RepoName: "packages", Reason: "percent", Paused: true, CandidateFiles: 30, CandidateBytes: 1024, RepositoryFiles: 100})
	add("maintenance", "retention.run", "A repository retention run finished.", true, struct {
		DryRun bool `json:"dryRun"`
	}{false})
	add("maintenance", "blob_gc.run", "A blob garbage collection run finished.", false, struct {
		DryRun bool `json:"dryRun"`
	}{false})
	add("migration", "migration_source.create", "A migration source was configured.", false, nameDetail{"source"})
	add("migration", "migration_source.provision", "Repositories were provisioned from a migration source.", false, struct {
		SourceName string `json:"sourceName"`
		Created    int    `json:"created"`
	}{"source", 2})
	add("migration", "migration_job.start", "A migration job started.", true, jobDetail{"packages"})
	add("migration", "migration_job.complete", "A migration job finished.", true, struct {
		Discovered int `json:"discovered"`
		Imported   int `json:"imported"`
	}{20, 20})
	add("migration", "migration_job.resume", "A migration job resumed.", true, jobDetail{"packages"})
	add("migration", "migration.verify", "Migration verification finished.", true, struct {
		TargetRepoID    string `json:"targetRepoId"`
		ReadyForCutover bool   `json:"readyForCutover"`
	}{repo, true})
	add("migration", "migration_cutover.sync", "A migration cutover sync was queued.", true, jobDetail{"packages"})
	add("migration", "migration_cutover.retry", "A migration cutover retry was queued.", true, jobDetail{"packages"})
	add("webhook", "webhook.ping", "An administrator sent a test to one webhook.", false, struct {
		WebhookName string `json:"webhookName"`
		Test        bool   `json:"test"`
	}{"example", true})
	return entries
}
