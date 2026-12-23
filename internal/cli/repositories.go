package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ccsert/arka/pkg/api"
	"github.com/spf13/cobra"
)

type repositoryProxyFlags struct {
	url, username, password string
	clearAuth               bool
	streaming               bool
}

func (p *repositoryProxyFlags) bind(cmd *cobra.Command) {
	cmd.Flags().StringVar(&p.url, "proxy-url", "", "Outbound proxy URL (empty disables it)")
	cmd.Flags().StringVar(&p.username, "proxy-username", "", "Outbound proxy username")
	cmd.Flags().StringVar(&p.password, "proxy-password", "", "Outbound proxy password")
	cmd.Flags().BoolVar(&p.clearAuth, "clear-proxy-auth", false, "Remove outbound proxy credentials")
	cmd.Flags().BoolVar(&p.streaming, "streaming-download-enabled", false, "Enable progressive Raw and OCI blob proxy downloads")
}

func (p *repositoryProxyFlags) changed(cmd *cobra.Command) bool {
	for _, name := range []string{"proxy-url", "proxy-username", "proxy-password", "clear-proxy-auth", "streaming-download-enabled"} {
		if cmd.Flags().Changed(name) {
			return true
		}
	}
	return false
}

func (p *repositoryProxyFlags) apply(cmd *cobra.Command, in *api.UpstreamConfigInput) {
	in.ProxyURL = changedFlag(cmd, "proxy-url", &p.url)
	in.ProxyUsername = changedFlag(cmd, "proxy-username", &p.username)
	in.ProxyPassword = p.password
	in.ClearProxyAuth = p.clearAuth
	in.StreamingDownloadEnabled = changedFlag(cmd, "streaming-download-enabled", &p.streaming)
}

func (o *options) repositories() *cobra.Command {
	var createInput api.CreateRepositoryRequest
	var createProxy repositoryProxyFlags
	var createConfig repositoryFormatFlags
	var upstreamURL string
	create := o.operationWithBody("create", "createRepository", "", func(cmd *cobra.Command, _ []string) (any, error) {
		if createInput.Name == "" {
			return nil, fmt.Errorf("provide --name or a JSON body")
		}
		in := createInput
		cfg, err := createConfig.value(cmd)
		if err != nil {
			return nil, err
		}
		in.FormatConfig = cfg
		if upstreamURL != "" || createProxy.changed(cmd) {
			if upstreamURL == "" {
				return nil, fmt.Errorf("provide --upstream-url when configuring upstream settings")
			}
			in.Upstream = &api.UpstreamConfigInput{URL: upstreamURL, PullThroughPersist: true}
			createProxy.apply(cmd, in.Upstream)
		}
		return in, nil
	})
	create.Flags().StringVar(&createInput.Name, "name", "", "Repository name")
	create.Flags().StringVar(&createInput.Format, "format", "raw", "Package format")
	create.Flags().StringVar(&createInput.Type, "type", "hosted", "Repository type")
	create.Flags().StringVar(&createInput.Description, "description", "", "Description")
	create.Flags().BoolVar(&createInput.AnonymousRead, "anonymous-read", false, "Allow unauthenticated downloads")
	create.Flags().StringVar(&upstreamURL, "upstream-url", "", "Repository upstream URL")
	createProxy.bind(create)
	createConfig.bind(create)
	create.Flags().StringSliceVar(&createInput.MemberIDs, "member", nil, "Group member repository IDs")

	var desc string
	var online, anonymous bool
	var quota int64
	var warning int
	var members []string
	var updateProxy repositoryProxyFlags
	var updateConfig repositoryFormatFlags
	update := o.operationWithBody("update", "updateRepository", "", func(cmd *cobra.Command, _ []string) (any, error) {
		in := api.UpdateRepositoryRequest{
			Description: changedFlag(cmd, "description", &desc), AnonymousRead: changedFlag(cmd, "anonymous-read", &anonymous),
			Online: changedFlag(cmd, "online", &online), QuotaBytes: changedFlag(cmd, "quota-bytes", &quota),
			QuotaWarnPercent: changedFlag(cmd, "quota-warn-percent", &warning), MemberIDs: members,
		}
		cfg, err := updateConfig.value(cmd)
		if err != nil {
			return nil, err
		}
		in.FormatConfig = cfg
		if updateProxy.changed(cmd) {
			in.Upstream = &api.UpstreamConfigInput{}
			updateProxy.apply(cmd, in.Upstream)
		}
		return in, nil
	})
	update.Flags().StringVar(&desc, "description", "", "Description")
	update.Flags().BoolVar(&anonymous, "anonymous-read", false, "Allow unauthenticated downloads")
	update.Flags().BoolVar(&online, "online", false, "Bring the repository online")
	update.Flags().Int64Var(&quota, "quota-bytes", 0, "Storage quota bytes")
	update.Flags().IntVar(&warning, "quota-warn-percent", 0, "Quota warning threshold (percent)")
	update.Flags().StringSliceVar(&members, "member", nil, "Group member repository IDs")
	updateProxy.bind(update)
	updateConfig.bind(update)

	cmd := group("repo", "Manage repositories", o.operation("list", "listRepositories"),
		o.operation("get", "getRepository"), o.operation("proxy-status", "getProxyDiagnostics"), o.operation("check-upstream", "checkProxyUpstream"), create, update, o.operation("quotas", "setRepositoryQuotas"), o.operation("delete", "deleteRepository"),
		o.operation("promote", "promoteRepository"), o.operation("snippets", "getRepositorySnippets"),
		o.operation("artifacts", "listRepositoryArtifacts"), o.directoryDelete())
	cmd.Aliases = []string{"repos"}
	return cmd
}

func changedFlag[T any](cmd *cobra.Command, flag string, value *T) *T {
	if cmd.Flags().Changed(flag) {
		return value
	}
	return nil
}

func (o *options) assets() *cobra.Command {
	upload := &cobra.Command{
		Use: "upload <repo-name> <remote-path> <local-file>", Short: "Upload a file through the repository data plane", Args: cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.newClient(cmd)
			if err != nil {
				return err
			}
			in, err := os.Open(args[2])
			if err != nil {
				return err
			}
			defer in.Close()
			if err := c.UploadAsset(cmd.Context(), args[0], args[1], in, ""); err != nil {
				return err
			}
			return o.done(cmd, fmt.Sprintf("Uploaded %s to %s/%s", args[2], args[0], args[1]))
		},
	}
	download := &cobra.Command{
		Use: "download <repo-name> <remote-path> <local-file>", Short: "Download an asset into a local file", Args: cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.newClient(cmd)
			if err != nil {
				return err
			}
			file, err := os.CreateTemp(filepath.Dir(args[2]), ".arka-download-*")
			if err != nil {
				return err
			}
			defer os.Remove(file.Name())
			err = c.DownloadAsset(cmd.Context(), args[0], args[1], file)
			if err := errors.Join(err, file.Close()); err != nil {
				return err
			}
			if err := os.Rename(file.Name(), args[2]); err != nil {
				return err
			}
			return o.done(cmd, "Downloaded "+args[2])
		},
	}
	inspect := o.operation("inspect", "getRepositoryAssetDetail")
	inspect.Use = "inspect <repo-id>"
	tree := o.operation("tree", "browseRepositoryTree")
	tree.Use = "tree <repo-id>"
	cmd := group("asset", "Manage repository assets", o.operation("list", "listRepositoryAssets"),
		o.operation("dependencies", "getAssetDependencies"),
		o.operation("delete-impact", "getAssetDeleteImpact"), o.operation("delete", "deleteRepositoryAsset"), o.operation("delete-refs", "deleteRepositoryNamedReferences"), inspect, tree, o.operation("review", "reviewAssets"), o.operation("space", "reviewAssetSpace"), o.operation("reports", "listRepositoryReports"), o.operation("report-settings", "getReportSettings"), o.operation("save-report-settings", "saveReportSettings"), o.operation("team-home", "saveTeamReportHome"), o.operation("html-report", "getRepositoryHTMLReport"), upload, download)
	cmd.Aliases = []string{"assets"}
	return cmd
}

func (o *options) retention() *cobra.Command {
	var in api.RetentionRunRequest
	run := o.operationWithBody("run", "runRepositoryRetention", "", func(_ *cobra.Command, _ []string) (any, error) {
		if !in.DryRun && in.PlanID == "" {
			return nil, fmt.Errorf("run a preview first, then supply --plan-id with --dry-run=false")
		}
		if in.DryRun && in.PlanID != "" {
			return nil, fmt.Errorf("--plan-id requires --dry-run=false")
		}
		return in, nil
	})
	run.Flags().StringVar(&in.PlanID, "plan-id", "", "Confirm the exact saved preview with --dry-run=false")
	run.Flags().BoolVar(&in.DryRun, "dry-run", true, "Preview retention without deleting")
	var policy api.UpsertRetentionPolicyRequest
	set := o.operationWithBody("set", "upsertRepositoryRetention", "", func(cmd *cobra.Command, _ []string) (any, error) {
		for _, name := range []string{"enabled", "manual-only", "max-age-days", "keep-last-versions", "path-prefix", "include-regex", "exclude-regex", "min-size-bytes"} {
			if cmd.Flags().Changed(name) {
				return policy, nil
			}
		}
		return nil, fmt.Errorf("provide retention policy flags or a JSON body")
	})
	set.Flags().BoolVar(&policy.ManualOnly, "manual-only", false, "Allow confirmed runs without automatic scheduling")
	set.Flags().BoolVar(&policy.Enabled, "enabled", true, "Enable the policy")
	set.Flags().IntVar(&policy.MaxAgeDays, "max-age-days", 0, "Maximum age in days")
	set.Flags().IntVar(&policy.KeepLastVersions, "keep-last-versions", 0, "Keep the newest N assets, Maven snapshot builds, or distinct OCI manifest digests")
	set.Flags().StringVar(&policy.PathPrefix, "path-prefix", "", "Only consider paths under this prefix")
	set.Flags().StringVar(&policy.IncludeRegex, "include-regex", "", "Only consider paths matching this expression")
	set.Flags().StringVar(&policy.ExcludeRegex, "exclude-regex", "", "Protect paths matching this expression")
	set.Flags().Int64Var(&policy.MinSizeBytes, "min-size-bytes", 0, "Minimum eligible asset size in bytes")
	library := group("library", "Manage reusable retention policies", o.operation("list", "listRetentionDefinitions"), o.operation("publish", "publishRetentionDefinition"), o.operation("bind", "changeRetentionBindings"), o.operation("impact", "previewRetentionBindings"),
		o.operation("archive", "setRetentionArchive"), o.operation("impact-job", "enqueueRetentionImpact"), o.operation("overview", "getRetentionOverview"))
	return group("retention", "Manage repository retention", library, o.retentionPreflight(),
		o.operation("recovery", "setRecoveryDays"),
		o.operation("holds", "listRetentionHolds"), o.operation("hold", "changeRetentionHolds"),
		o.operation("protection", "setRetentionProtection"), o.operation("explain", "explainRetention"),
		o.operation("restore", "restoreRetention"),
		o.operation("schedule", "setRetentionSchedule"),
		o.operation("history", "listRetentionHistory"),
		o.operation("bin", "listRecoveryBatches"),
		o.operation("items", "listRetentionHistoryItems"),
		o.operation("get", "getRepositoryRetention"), set, run,
	)
}
