package cli

import (
	"errors"
	"fmt"
	"time"

	"github.com/ccsert/arka/pkg/api"
	"github.com/spf13/cobra"
)

func (o *options) migration() *cobra.Command {
	jobs := o.operation("jobs", "listMigrationJobs")
	jobs.AddCommand(o.operation("list", "listMigrationJobs"), o.operation("get", "getMigrationJob"))
	var provision api.ProvisionFromSourceRequest
	provisionCmd := o.operationWithBody("provision", "provisionFromMigrationSource", "", func(_ *cobra.Command, _ []string) (any, error) {
		return provision, nil
	})
	provisionCmd.Flags().StringVar(&provision.Mode, "mode", "hosted", "Provision mode (hosted, pull_through_proxy or preserve_topology)")
	provisionCmd.Flags().StringVar(&provision.NamePrefix, "prefix", "", "Target repository name prefix")
	provisionCmd.Flags().BoolVar(&provision.AnonymousRead, "anonymous-read", false, "Allow unauthenticated downloads")
	provisionCmd.Flags().BoolVar(&provision.DryRun, "dry-run", false, "Preview the provisioning plan")

	var start api.StartMigrationJobRequest
	var since string
	startCmd := o.operationWithBody("start", "startMigrationJob", "", func(_ *cobra.Command, _ []string) (any, error) {
		if start.SourceID == "" || start.SourceRepoName == "" || start.TargetRepoID == "" {
			return nil, fmt.Errorf("provide --source-id, --source-repo and --target-repo-id or a JSON body")
		}
		if since != "" {
			watermark, err := time.Parse(time.RFC3339Nano, since)
			if err != nil {
				return nil, fmt.Errorf("--since must be an RFC3339 timestamp: %w", err)
			}
			start.Since = &watermark
		}
		return start, nil
	})
	startCmd.Flags().StringVar(&start.SourceID, "source-id", "", "Migration source ID")
	startCmd.Flags().StringVar(&start.SourceRepoName, "source-repo", "", "Source repository name")
	startCmd.Flags().StringVar(&start.TargetRepoID, "target-repo-id", "", "Target repository ID")
	startCmd.Flags().BoolVar(&start.DryRun, "dry-run", false, "Discover and count assets without writing bytes")
	startCmd.Flags().StringVar(&since, "since", "", "Inclusive RFC3339 timestamp for an incremental import")
	startCmd.Flags().BoolVar(&start.Cutover, "cutover", false, "Reconcile Nexus governance and maintain an incremental checkpoint")

	sources := group("sources", "Manage migration sources", o.operation("list", "listMigrationSources"),
		o.migrationSourceAdd("add"), o.operation("test", "testMigrationSource"), o.operation("delete", "deleteMigrationSource"))
	preflight := o.operation("preflight", "preflightMigrationSource")
	preflight.Use = "preflight <source-id>"
	cmd := group("migration", "Migrate artifacts", sources, o.migrationSourceAdd("add-source"),
		o.operation("drivers", "listMigrationDrivers"), o.operation("discover", "discoverMigrationSourceRepositories"), preflight, provisionCmd, startCmd, jobs,
		o.operation("resume", "resumeMigrationJob"), o.migrationVerify())
	cmd.Aliases = []string{"migrate"}
	cmd.AddCommand(o.migrationCutoverCheck(), o.operation("reconciliation", "getMigrationReconciliation"),
		o.migrationCutoverSync(), o.migrationRetryFailed())
	return cmd
}

func (o *options) migrationSourceAdd(name string) *cobra.Command {
	var in api.CreateMigrationSourceRequest
	cmd := o.operationWithBody(name, "createMigrationSource", "", func(_ *cobra.Command, _ []string) (any, error) {
		if in.Name == "" || in.BaseURL == "" {
			return nil, fmt.Errorf("provide --name and --base-url or a JSON body")
		}
		return in, nil
	})
	cmd.Flags().StringVar(&in.Name, "name", "", "Migration source name")
	cmd.Flags().StringVar(&in.Driver, "driver", "nexus3", "Migration source driver")
	cmd.Flags().StringVar(&in.BaseURL, "base-url", "", "Source base URL")
	cmd.Flags().StringVar(&in.Username, "username", "", "Source username")
	cmd.Flags().StringVar(&in.Password, "password", "", "Source password, or Artifactory API key without --username")
	cmd.Flags().StringVar(&in.BearerToken, "bearer-token", "", "Source bearer token")
	return cmd
}

func (o *options) migrationVerify() *cobra.Command {
	var source string
	var allowExtra, strictExtra bool
	var input api.VerifyMigrationRequest
	cmd := &cobra.Command{
		Use: "verify", Short: "Verify inventory and optional live bytes before migration cutover", Args: cobra.NoArgs,
		Annotations: map[string]string{OperationAnnotation: "verifyMigrationParity"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := o.newClient(cmd)
			if err != nil {
				return err
			}
			allow := allowExtra && !strictExtra
			request := input
			request.AllowExtraInArka = &allow
			report, err := c.VerifyMigrationParity(cmd.Context(), source, request)
			if err != nil {
				return err
			}
			if o.json {
				err = printJSON(cmd, report)
			} else {
				status := "READY"
				if !report.ReadyForCutover {
					status = "NOT READY"
				}
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s %s -> %s | remote=%d local=%d matched=%d byte-verified=%d skipped-generated=%d missing=%d mismatched=%d extra=%d shadow=%d/%d (%d ms)\n",
					status, report.SourceRepoName, report.TargetRepoName, report.TotalRemote, report.TotalLocal,
					report.Matched, report.ByteVerifiedCount, report.SkippedGeneratedCount, report.MissingCount, report.ChecksumMismatchCount, report.ExtraInArkaCount,
					report.ShadowReadPassed, report.ShadowReadChecked, report.DurationMs)
				for _, blocker := range report.Blockers {
					if err != nil {
						break
					}
					detail := blocker.Detail
					if blocker.Path != "" {
						detail += fmt.Sprintf(" [%s]", blocker.Path)
					}
					_, err = fmt.Fprintf(cmd.OutOrStdout(), "  %s (%d): %s\n", blocker.Code, blocker.Count, detail)
				}
			}
			if err != nil {
				return err
			}
			if !report.ReadyForCutover {
				return errors.New("migration cutover verification did not pass")
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&source, "source", "", "Migration source ID")
	cmd.Flags().StringVar(&input.SourceRepoName, "source-repo", "", "Source repository name")
	cmd.Flags().StringVar(&input.TargetRepoID, "target-repo", "", "Target repository ID")
	cmd.Flags().IntVar(&input.ShadowReadSample, "shadow-read", 0, "Number of digest-matched paths to shadow-read (0–100)")
	cmd.Flags().BoolVar(&allowExtra, "allow-extra", true, "Allow extra paths in Arka")
	cmd.Flags().BoolVar(&strictExtra, "strict-extra", false, "Fail when extra paths exist in Arka")
	cmd.MarkFlagsMutuallyExclusive("allow-extra", "strict-extra")
	for _, name := range []string{"source", "source-repo", "target-repo"} {
		_ = cmd.MarkFlagRequired(name)
	}
	return cmd
}
