// Package cli implements the arkactl command tree.
package cli

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/buildinfo"
	"github.com/ccsert/arka/pkg/client"
	"github.com/spf13/cobra"
)

const OperationAnnotation = "arka.operationId"

// Version is the legacy -X injection target for arkactl. New builds use buildinfo.Version.
var Version = buildinfo.DevelopmentVersion

type options struct {
	url, token, profile string
	json                bool
	timeout             time.Duration
}

// Execute runs arkactl and returns its process exit code.
func Execute() int {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	cmd := NewRootCmd()
	if err := cmd.ExecuteContext(ctx); err != nil {
		fmt.Fprintln(cmd.ErrOrStderr(), err)
		return 1
	}
	return 0
}

// NewRootCmd constructs an independent command tree for each invocation.
func NewRootCmd() *cobra.Command {
	opts := &options{}
	root := &cobra.Command{
		Use: "arkactl", Short: "Arka operator and CI command-line interface",
		SilenceUsage: true, SilenceErrors: true,
	}
	root.PersistentFlags().StringVar(&opts.url, "url", "", "Arka server URL (overrides ARKA_URL and profile)")
	root.PersistentFlags().StringVar(&opts.token, "token", "", "Bearer token (overrides ARKA_TOKEN and profile)")
	root.PersistentFlags().StringVar(&opts.profile, "profile", "", "Configuration profile")
	root.PersistentFlags().BoolVar(&opts.json, "json", false, "Emit machine-readable JSON")
	root.PersistentFlags().DurationVar(&opts.timeout, "timeout", 60*time.Second, "Request timeout")

	root.AddCommand(
		opts.selectorCommands(), opts.routingCommands(), opts.outboundProxyCommands(),
		opts.auth(), opts.login(), opts.apiCommands(), opts.completion(),
		opts.operation("health", "getHealth"), opts.operation("liveness", "getLiveness"), opts.ready(),
		opts.operation("overview", "getOverview"), opts.operation("nexus3-compat", "getNexus3CompatStatus"), opts.operation("observability", "getObservabilityStatus"),
		group("branding", "Manage console branding", opts.operation("get", "getSystemBranding"), opts.operation("update", "updateSystemBranding"), opts.operation("reset", "resetSystemBranding")),
		opts.users(), opts.tokens(), group("audits", "Browse audit events", opts.operation("list", "listAuditEvents"), opts.operation("export", "exportAuditEvents")),
		group("formats", "Inspect package formats", opts.operation("list", "listFormats")),
		opts.repositories(), opts.assets(), opts.properties(), opts.builds(), opts.operation("search", "searchAssets"), opts.retention(), opts.pools(), opts.jobs(), opts.migration(),
		opts.webhooks(), group("gc", "Manage blob garbage collection", opts.gcRun()),
		opts.teams(), opts.ldap(), opts.oidc(), opts.grants(), opts.security(),
		&cobra.Command{Use: "version", Short: "Print the arkactl version", Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				info := buildinfo.Current()
				if buildinfo.Version == "" && Version != "" && Version != buildinfo.DevelopmentVersion {
					info.Version = Version
				}
				if opts.json {
					return printJSON(cmd, info)
				}
				_, err := fmt.Fprintln(cmd.OutOrStdout(), info.Version)
				return err
			}},
	)
	return root
}

func group(name, description string, commands ...*cobra.Command) *cobra.Command {
	cmd := &cobra.Command{Use: name, Short: description}
	cmd.AddCommand(commands...)
	return cmd
}

func (o *options) newClient(cmd *cobra.Command) (*client.Client, error) {
	if o.timeout <= 0 {
		return nil, fmt.Errorf("timeout must be positive")
	}
	saved, err := readConfig()
	if err != nil {
		return nil, err
	}
	profile := saved.Profiles[saved.selected(o.profile)]
	base := firstNonempty(o.url, os.Getenv("ARKA_URL"), profile.URL, "http://localhost:8080")
	token := firstNonempty(o.token, os.Getenv("ARKA_TOKEN"))
	c := client.New(base, token)
	if cmd.Flags().Changed("token") {
		c.Token = o.token
	} else if token == "" && (c.BaseURL == strings.TrimRight(profile.URL, "/") || (profile.URL == "" && c.BaseURL == "http://localhost:8080")) {
		c.Token = profile.Token
	}
	c.HTTPClient.Timeout = o.timeout
	return c, nil
}

func firstNonempty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
