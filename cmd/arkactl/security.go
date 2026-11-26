package main

import (
	"context"

	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
	"github.com/spf13/cobra"
)

func securityCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "security", Short: "Manage supply-chain security"}
	cmd.AddCommand(securityPolicyCmd())
	cmd.AddCommand(securityScansCmd())
	cmd.AddCommand(securityAllowlistsCmd())
	cmd.AddCommand(securitySbomsCmd())
	cmd.AddCommand(securitySignaturesCmd())
	cmd.AddCommand(securitySigningKeysCmd())
	return cmd
}

func securityPolicyCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "policy"}
	get := rbacCommand("get REPO_ID", 1, func(ctx context.Context, c *client.Client, args []string) (api.SecurityPolicy, error) {
		return c.GetRepositorySecurityPolicy(ctx, args[0])
	})
	cmd.AddCommand(get)
	set := rbacCommand("set REPO_ID FILE", 2, func(ctx context.Context, c *client.Client, args []string) (api.SecurityPolicy, error) {
		in, err := readRBACInput[api.UpsertSecurityPolicyRequest](args[1])
		if err != nil {
			return api.SecurityPolicy{}, err
		}
		return c.UpsertRepositorySecurityPolicy(ctx, args[0], in)
	})
	cmd.AddCommand(set)
	return cmd
}

func securityScansCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "scans"}
	var filter client.SecurityScanFilter
	list := rbacCommand("list REPO_ID", 1, func(ctx context.Context, c *client.Client, args []string) (api.VulnerabilityScanList, error) {
		return c.ListRepositoryScans(ctx, args[0], filter)
	})
	list.Flags().StringVar(&filter.Path, "path", "", "Filter by exact asset path")
	list.Flags().IntVar(&filter.Limit, "limit", 50, "Maximum results")
	list.Flags().IntVar(&filter.Offset, "offset", 0, "Skip existing results")
	cmd.AddCommand(list)
	trigger := rbacCommand("trigger REPO_ID FILE", 2, func(ctx context.Context, c *client.Client, args []string) (api.VulnerabilityScan, error) {
		in, err := readRBACInput[api.TriggerScanRequest](args[1])
		if err != nil {
			return api.VulnerabilityScan{}, err
		}
		return c.TriggerRepositoryScan(ctx, args[0], in)
	})
	cmd.AddCommand(trigger)
	get := rbacCommand("get ID", 1, func(ctx context.Context, c *client.Client, args []string) (api.VulnerabilityScan, error) {
		return c.GetVulnerabilityScan(ctx, args[0])
	})
	cmd.AddCommand(get)
	return cmd
}

func securityAllowlistsCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "allowlists"}
	list := rbacCommand("list REPO_ID", 1, func(ctx context.Context, c *client.Client, args []string) (api.QuarantineAllowlistList, error) {
		return c.ListQuarantineAllowlists(ctx, args[0])
	})
	cmd.AddCommand(list)
	create := rbacCommand("create REPO_ID FILE", 2, func(ctx context.Context, c *client.Client, args []string) (api.QuarantineAllowlist, error) {
		in, err := readRBACInput[api.CreateQuarantineAllowlistRequest](args[1])
		if err != nil {
			return api.QuarantineAllowlist{}, err
		}
		return c.CreateQuarantineAllowlist(ctx, args[0], in)
	})
	cmd.AddCommand(create)
	remove := rbacDelete("delete REPO_ID ID", 2, func(ctx context.Context, c *client.Client, args []string) error {
		return c.DeleteQuarantineAllowlist(ctx, args[0], args[1])
	})
	cmd.AddCommand(remove)
	return cmd
}

func securitySbomsCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "sboms"}
	var path string
	list := rbacCommand("list REPO_ID", 1, func(ctx context.Context, c *client.Client, args []string) (api.AssetSBOMList, error) {
		return c.ListRepositorySBOMs(ctx, args[0], path)
	})
	list.Flags().StringVar(&path, "path", "", "Filter by exact asset path")
	cmd.AddCommand(list)
	put := rbacCommand("put REPO_ID FILE", 2, func(ctx context.Context, c *client.Client, args []string) (api.AssetSBOM, error) {
		in, err := readRBACInput[api.UpsertSBOMRequest](args[1])
		if err != nil {
			return api.AssetSBOM{}, err
		}
		return c.UpsertAssetSBOM(ctx, args[0], in)
	})
	cmd.AddCommand(put)
	remove := rbacDelete("delete REPO_ID ID", 2, func(ctx context.Context, c *client.Client, args []string) error {
		return c.DeleteAssetSBOM(ctx, args[0], args[1])
	})
	cmd.AddCommand(remove)
	return cmd
}

func securitySignaturesCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "signatures"}
	var path string
	list := rbacCommand("list REPO_ID", 1, func(ctx context.Context, c *client.Client, args []string) (api.AssetSignatureList, error) {
		return c.ListAssetSignatures(ctx, args[0], path)
	})
	list.Flags().StringVar(&path, "path", "", "Filter by exact asset path")
	cmd.AddCommand(list)
	attach := rbacCommand("attach REPO_ID FILE", 2, func(ctx context.Context, c *client.Client, args []string) (api.AssetSignature, error) {
		in, err := readRBACInput[api.AttachAssetSignatureRequest](args[1])
		if err != nil {
			return api.AssetSignature{}, err
		}
		return c.AttachAssetSignature(ctx, args[0], in)
	})
	cmd.AddCommand(attach)
	remove := rbacDelete("delete REPO_ID ID", 2, func(ctx context.Context, c *client.Client, args []string) error {
		return c.DeleteAssetSignature(ctx, args[0], args[1])
	})
	cmd.AddCommand(remove)
	return cmd
}

func securitySigningKeysCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "signing-keys"}
	list := rbacCommand("list", 0, func(ctx context.Context, c *client.Client, args []string) (api.SigningKeyList, error) {
		return c.ListSigningKeys(ctx)
	})
	cmd.AddCommand(list)
	generate := rbacCommand("generate FILE", 1, func(ctx context.Context, c *client.Client, args []string) (api.SigningKey, error) {
		in, err := readRBACInput[api.GenerateSigningKeyRequest](args[0])
		if err != nil {
			return api.SigningKey{}, err
		}
		return c.GenerateSigningKey(ctx, in)
	})
	cmd.AddCommand(generate)
	public := rbacCommand("public ID", 1, func(ctx context.Context, c *client.Client, args []string) (api.SigningPublicKey, error) {
		return c.GetSigningPublicKey(ctx, args[0])
	})
	cmd.AddCommand(public)
	remove := rbacDelete("delete ID", 1, func(ctx context.Context, c *client.Client, args []string) error {
		return c.DeleteSigningKey(ctx, args[0])
	})
	cmd.AddCommand(remove)
	return cmd
}
