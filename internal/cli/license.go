package cli

import (
	"github.com/ccsert/arka/pkg/api"
	"github.com/spf13/cobra"
)

func (o *options) licenseCommands() *cobra.Command {
	var mode string
	var allowed, denied []string
	var blockUnknown, clearAllowed, clearDenied bool
	set := o.operationWithBody("set", "updateRepositoryLicensePolicy", "", func(cmd *cobra.Command, _ []string) (any, error) {
		in := api.LicensePolicyInput{LicensePolicyMode: mode}
		if cmd.Flags().Changed("block-unknown") {
			in.BlockUnknownLicense = &blockUnknown
		}
		if clearAllowed || cmd.Flags().Changed("allow") {
			in.AllowedLicenses = &allowed
		}
		if clearDenied || cmd.Flags().Changed("deny") {
			in.DeniedLicenses = &denied
		}
		return in, nil
	})
	set.Flags().StringVar(&mode, "mode", "", "License policy mode: off, audit, or enforce")
	set.Flags().StringArrayVar(&allowed, "allow", []string{}, "SPDX identifier or WITH term (repeatable, replaces the allowlist)")
	set.Flags().StringArrayVar(&denied, "deny", []string{}, "SPDX identifier or WITH term (repeatable, replaces the denylist)")
	set.Flags().BoolVar(&blockUnknown, "block-unknown", false, "Treat unknown and missing license evidence as violations")
	set.Flags().BoolVar(&clearAllowed, "clear-allowlist", false, "Clear the license allowlist")
	set.Flags().BoolVar(&clearDenied, "clear-denylist", false, "Clear the license denylist")
	set.MarkFlagsMutuallyExclusive("allow", "clear-allowlist")
	set.MarkFlagsMutuallyExclusive("deny", "clear-denylist")
	return group("licenses", "Manage repository license policy and inspect compliance", set,
		o.operation("get", "getRepositorySecurityPolicy"),
		o.operation("summary", "getRepositoryLicenseCompliance"))
}
