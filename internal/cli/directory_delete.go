package cli

import (
	"fmt"

	"github.com/ccsert/arka/pkg/api"
	"github.com/spf13/cobra"
)

func (o *options) directoryDelete() *cobra.Command {
	var dryRun bool
	var confirm, fingerprint string
	var days int
	cmd := &cobra.Command{
		Use: "delete-directory <repo-id> <prefix>", Short: "Preview or confirm a hosted repository directory deletion",
		Args: cobra.ExactArgs(2), Annotations: map[string]string{OperationAnnotation: "previewDirectoryDelete,deleteRepositoryDirectory"},
		RunE: func(cmd *cobra.Command, args []string) error {
			if dryRun == (confirm != "") {
				return fmt.Errorf("provide exactly one of --dry-run or --confirm <prefix>")
			}
			if confirm != "" && confirm != args[1] {
				return fmt.Errorf("--confirm must exactly match the prefix argument")
			}
			if dryRun && (cmd.Flags().Changed("expected-fingerprint") || cmd.Flags().Changed("recovery-days")) {
				return fmt.Errorf("recovery and fingerprint flags are only valid with --confirm")
			}
			if cmd.Flags().Changed("recovery-days") && (days < 1 || days > 30 || fingerprint == "") {
				return fmt.Errorf("--recovery-days must be 1 to 30 and requires --expected-fingerprint from the preview")
			}
			if cmd.Flags().Changed("expected-fingerprint") && fingerprint == "" {
				return fmt.Errorf("--expected-fingerprint cannot be empty")
			}
			c, err := o.newClient(cmd)
			if err != nil {
				return err
			}
			if dryRun {
				p, err := c.PreviewDirectoryDelete(cmd.Context(), args[0], api.PreviewDirectoryDeleteRequest{Prefix: args[1]})
				if err != nil {
					return err
				}
				if o.json {
					return printJSON(cmd, p)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s: %d assets, %d bytes, %d denied, allowed=%t\n", p.Prefix, p.MatchedCount, p.TotalBytes, p.DeniedCount, p.Allowed)
				if p.Fingerprint != "" {
					fmt.Fprintf(cmd.OutOrStdout(), "Review with --expected-fingerprint %s\n", p.Fingerprint)
					if p.RecoveryDays > 0 {
						fmt.Fprintf(cmd.OutOrStdout(), "Add --recovery-days %d for a recoverable deletion. Omitting it permanently deletes the files.\n", p.RecoveryDays)
					}
				}
				for _, path := range p.SamplePaths {
					fmt.Fprintln(cmd.OutOrStdout(), path)
				}
				return nil
			}
			out, err := c.DeleteRepositoryDirectory(cmd.Context(), args[0], api.DeleteDirectoryRequest{Prefix: args[1], ConfirmPrefix: confirm, ExpectedFingerprint: fingerprint, RecoveryDays: days})
			if err != nil {
				return err
			}
			if o.json {
				return printJSON(cmd, out)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s: deleted %d assets, released %d bytes\n", out.Prefix, out.DeletedCount, out.DeletedBytes)
			return err
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Preview the directory and check permissions")
	cmd.Flags().StringVar(&confirm, "confirm", "", "Confirm by repeating the directory prefix")
	cmd.Flags().StringVar(&fingerprint, "expected-fingerprint", "", "Reject changes since the reviewed directory preview")
	cmd.Flags().IntVar(&days, "recovery-days", 0, "Require the recovery period from the preview. Omit for permanent deletion")
	return cmd
}
