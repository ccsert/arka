package cli

import (
	"errors"
	"fmt"
	"time"

	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
	"github.com/spf13/cobra"
)

func (o *options) migrationCutoverSync() *cobra.Command {
	var since string
	cmd := o.operationWithBody("sync", "syncMigrationCutover", "", func(_ *cobra.Command, _ []string) (any, error) {
		var req api.MigrationSyncRequest
		if since != "" {
			t, err := time.Parse(time.RFC3339Nano, since)
			if err != nil {
				return nil, fmt.Errorf("invalid --since: %w", err)
			}
			req.Since = &t
		}
		return req, nil
	})
	cmd.Flags().StringVar(&since, "since", "", "Expected saved watermark (RFC3339)")
	return cmd
}

func (o *options) migrationRetryFailed() *cobra.Command {
	var req api.RetryFailedMigrationRequest
	cmd := o.operationWithBody("retry-failed", "retryFailedMigrationItems", "", func(_ *cobra.Command, _ []string) (any, error) { return req, nil })
	cmd.Flags().StringVar(&req.Kind, "kind", "", "Reconciliation item kind")
	cmd.Flags().StringVar(&req.Repository, "repository", "", "Source repository name")
	cmd.Flags().StringArrayVar(&req.ItemIDs, "item-id", nil, "Exact reconciliation item ID (repeatable)")
	return cmd
}

func (o *options) migrationCutoverCheck() *cobra.Command {
	var sourceWide bool
	cmd := &cobra.Command{
		Use: "cutover-check <id>", Short: "Require verified Nexus cutover readiness", Args: cobra.ExactArgs(1),
		Annotations: map[string]string{OperationAnnotation: "getMigrationCutoverReadiness"},
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.newClient(cmd)
			if err != nil {
				return err
			}
			report, err := c.GetMigrationCutoverReadiness(cmd.Context(), args[0], &client.GetMigrationCutoverReadinessParams{SourceWide: &sourceWide})
			if err != nil {
				return err
			}
			if o.json {
				err = printJSON(cmd, report)
			} else {
				for _, repo := range report.Items {
					if _, err = fmt.Fprintf(cmd.OutOrStdout(), "%s %s -> %s | blockers=%d\n", repo.Status, repo.SourceRepository, repo.TargetRepository, repo.BlockerTotal); err != nil {
						return err
					}
				}
			}
			if err != nil {
				return err
			}
			if report.Total == 0 || report.Verified != report.Total || report.Blocked != 0 || report.ManualRequired != 0 {
				return errors.New("migration cutover readiness did not pass")
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&sourceWide, "source-wide", false, "Check all enrolled repositories for the same Nexus source")
	return cmd
}
