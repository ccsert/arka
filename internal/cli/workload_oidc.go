package cli

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/ccsert/arka/pkg/api"
	"github.com/spf13/cobra"
)

func (o *options) workloadOIDCProviders() *cobra.Command {
	return group("workload-providers", "Manage workload OIDC providers",
		o.operation("list", "listWorkloadOIDCProviders"),
		o.operation("get", "getWorkloadOIDCProvider"),
		o.operation("create", "createWorkloadOIDCProvider"),
		o.operation("update", "updateWorkloadOIDCProvider"),
		o.operation("delete", "deleteWorkloadOIDCProvider"))
}

func (o *options) exchangeOIDC() *cobra.Command {
	var in api.ExchangeWorkloadOIDCTokenRequest
	var jwtFile string
	var ttl int
	cmd := &cobra.Command{
		Use: "exchange-oidc", Short: "Exchange a CI OIDC JWT for a short-lived Arka token", Args: cobra.NoArgs,
		Annotations: map[string]string{OperationAnnotation: "exchangeWorkloadOIDCToken"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			r := cmd.InOrStdin()
			if jwtFile != "-" {
				f, err := os.Open(jwtFile)
				if err != nil {
					return err
				}
				defer f.Close()
				r = f
			}
			const limit = 64 << 10
			raw, err := io.ReadAll(io.LimitReader(r, limit+1))
			if err != nil {
				return err
			}
			in.JWT = strings.TrimSpace(string(raw))
			if len(raw) > limit || in.JWT == "" {
				return fmt.Errorf("provide a non-empty OIDC JWT of at most %d bytes", limit)
			}
			if cmd.Flags().Changed("ttl-seconds") {
				in.TTLSeconds = &ttl
			}
			c, err := o.newClient(cmd)
			if err != nil {
				return err
			}
			c.Token = ""
			out, err := c.ExchangeWorkloadOIDCToken(cmd.Context(), in)
			if err != nil {
				return err
			}
			if o.json {
				return printJSON(cmd, out)
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), out.Token)
			return err
		},
	}
	cmd.Flags().StringVar(&in.Provider, "provider", "", "Exact workload OIDC provider name")
	cmd.Flags().StringVar(&jwtFile, "jwt-file", "-", "Read the OIDC JWT from a file or stdin (-)")
	cmd.Flags().StringSliceVar(&in.Scopes, "scope", nil, "Requested token scopes")
	cmd.Flags().IntVar(&ttl, "ttl-seconds", 0, "Requested token lifetime in seconds")
	_ = cmd.MarkFlagRequired("provider")
	return cmd
}
