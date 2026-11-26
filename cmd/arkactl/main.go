package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"text/tabwriter"

	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
	"github.com/spf13/cobra"
)

type cliConfig struct {
	URL   string `json:"url"`
	Token string `json:"token"`
}

var (
	flagURL   string
	flagToken string
	flagJSON  bool
)

func main() {
	root := &cobra.Command{
		Use:   "arkactl",
		Short: "Arka operator & CI command-line interface",
	}

	root.PersistentFlags().StringVar(&flagURL, "url", "", "Arka server URL (overrides ARKA_URL and saved config)")
	root.PersistentFlags().StringVar(&flagToken, "token", "", "Bearer session or API token (overrides ARKA_TOKEN)")
	root.PersistentFlags().BoolVar(&flagJSON, "json", false, "Emit machine-readable JSON output")

	root.AddCommand(
		loginCmd(),
		teamsCmd(),
		ldapCmd(),
		grantsCmd(),
		healthCmd(),
		readyCmd(),
		poolsCmd(),
		jobsCmd(),
		securityCmd(),
		observabilityCmd(),
		formatsCmd(),
		repoCmd(),
		assetCmd(),
		migrationCmd(),
		webhookCmd(),
		gcCmd(),
	)

	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func configPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "arka", "config.json")
}

func loadClient() *client.Client {
	var saved cliConfig
	if raw, err := os.ReadFile(configPath()); err == nil {
		_ = json.Unmarshal(raw, &saved)
	}
	baseURL := flagURL
	if baseURL == "" {
		baseURL = os.Getenv("ARKA_URL")
	}
	if baseURL == "" {
		baseURL = saved.URL
	}
	if baseURL == "" {
		baseURL = "http://localhost:8080"
	}
	tok := flagToken
	if tok == "" {
		tok = os.Getenv("ARKA_TOKEN")
	}
	if tok == "" {
		tok = saved.Token
	}
	return client.New(baseURL, tok)
}

func saveConfig(cfg cliConfig) error {
	p := configPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, raw, 0o600)
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func loginCmd() *cobra.Command {
	var user, pass string
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Authenticate and persist credentials to ~/.config/arka/config.json",
		RunE: func(cmd *cobra.Command, _ []string) error {
			c := loadClient()
			res, err := c.Login(cmd.Context(), user, pass)
			if err != nil {
				return err
			}
			if err := saveConfig(cliConfig{URL: c.BaseURL, Token: res.Token}); err != nil {
				return err
			}
			if flagJSON {
				return printJSON(res)
			}
			fmt.Printf("Logged in as %s (%s) on %s\n", res.User.Username, res.User.Role, c.BaseURL)
			return nil
		},
	}
	cmd.Flags().StringVarP(&user, "username", "u", "admin", "Username")
	cmd.Flags().StringVarP(&pass, "password", "p", "", "Password")
	_ = cmd.MarkFlagRequired("password")
	return cmd
}

func healthCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "health",
		Short: "Check Arka server health",
		RunE: func(cmd *cobra.Command, _ []string) error {
			res, err := loadClient().Health(cmd.Context())
			if err != nil {
				return err
			}
			if flagJSON {
				return printJSON(res)
			}
			fmt.Printf("status=%s version=%s\n", res.Status, res.Version)
			return nil
		},
	}
}

func observabilityCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "observability",
		Short: "Show live Prometheus/tracing/presign offload status and proxy cache counters",
		RunE: func(cmd *cobra.Command, _ []string) error {
			st, err := loadClient().GetObservabilityStatus(cmd.Context())
			if err != nil {
				return err
			}
			if flagJSON {
				return printJSON(st)
			}
			fmt.Printf("metrics=%v (%s) tracing=%v presign_redirect=%v (ttl=%ds min_bytes=%d)\n",
				st.MetricsEnabled, st.MetricsPath, st.TracingEnabled, st.PresignRedirectEnabled, st.PresignTTLSeconds, st.PresignMinBytes)
			fmt.Printf("http_requests=%d proxy_hits=%d proxy_misses=%d proxy_revalidated=%d proxy_neg_hits=%d presign_redirects=%d range_206=%d not_modified_304=%d blob_errors=%d\n",
				st.HTTPRequestsTotal, st.ProxyCacheHits, st.ProxyCacheMisses, st.ProxyRevalidated, st.ProxyNegativeHits,
				st.PresignRedirects, st.RangeRequests, st.NotModifiedCount, st.BlobStoreErrors)
			return nil
		},
	}
}

func formatsCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "formats", Short: "Inspect registered package format plugins"}
	cmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List registered formats and capabilities",
		RunE: func(cmd *cobra.Command, _ []string) error {
			res, err := loadClient().ListFormats(cmd.Context())
			if err != nil {
				return err
			}
			if flagJSON {
				return printJSON(res)
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
			fmt.Fprintln(tw, "FORMAT\tDISPLAY\tHOSTED\tPROXY\tGROUP\tNEXUS_COMPAT")
			for _, f := range res.Items {
				fmt.Fprintf(tw, "%s\t%s\t%v\t%v\t%v\t%v\n",
					f.Name, f.DisplayName, f.Capabilities.Hosted, f.Capabilities.Proxy, f.Capabilities.Group, f.Capabilities.NexusPathCompat)
			}
			return tw.Flush()
		},
	})
	return cmd
}

func repoCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "repo", Short: "Manage repositories"}

	var filterFormat, filterType string
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List repositories",
		RunE: func(cmd *cobra.Command, _ []string) error {
			res, err := loadClient().ListRepositories(cmd.Context(), filterFormat, filterType)
			if err != nil {
				return err
			}
			if flagJSON {
				return printJSON(res)
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
			fmt.Fprintln(tw, "ID\tNAME\tFORMAT\tTYPE\tASSETS\tENDPOINT")
			for _, r := range res.Items {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\n", r.ID, r.Name, r.Format, r.Type, r.AssetCount, r.EndpointURL)
			}
			return tw.Flush()
		},
	}
	listCmd.Flags().StringVar(&filterFormat, "format", "", "Filter by format")
	listCmd.Flags().StringVar(&filterType, "type", "", "Filter by type (hosted|proxy|group)")

	var name, format, rtype, desc, upstreamURL string
	var anonRead bool
	var members []string
	createCmd := &cobra.Command{
		Use:   "create",
		Short: "Create a hosted, proxy, or group repository",
		RunE: func(cmd *cobra.Command, _ []string) error {
			req := api.CreateRepositoryRequest{
				Name:          name,
				Format:        format,
				Type:          rtype,
				Description:   desc,
				AnonymousRead: anonRead,
				MemberIDs:     members,
			}
			if upstreamURL != "" {
				req.Upstream = &api.UpstreamConfigInput{URL: upstreamURL, PullThroughPersist: true}
			}
			res, err := loadClient().CreateRepository(cmd.Context(), req)
			if err != nil {
				return err
			}
			if flagJSON {
				return printJSON(res)
			}
			fmt.Printf("Created repository %s (%s/%s) -> %s\n", res.Name, res.Format, res.Type, res.EndpointURL)
			return nil
		},
	}
	createCmd.Flags().StringVar(&name, "name", "", "Repository name")
	createCmd.Flags().StringVar(&format, "format", "raw", "Package format (e.g. raw, maven)")
	createCmd.Flags().StringVar(&rtype, "type", "hosted", "Repository type (hosted|proxy|group)")
	createCmd.Flags().StringVar(&desc, "description", "", "Description")
	createCmd.Flags().BoolVar(&anonRead, "anonymous-read", false, "Allow unauthenticated downloads")
	createCmd.Flags().StringVar(&upstreamURL, "upstream-url", "", "Upstream URL for proxy repositories")
	createCmd.Flags().StringSliceVar(&members, "member", nil, "Member repository UUIDs for group repositories")
	_ = createCmd.MarkFlagRequired("name")

	deleteCmd := &cobra.Command{
		Use:   "delete <repo-id>",
		Short: "Delete a repository by ID",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := loadClient().DeleteRepository(cmd.Context(), args[0]); err != nil {
				return err
			}
			fmt.Printf("Deleted repository %s\n", args[0])
			return nil
		},
	}

	promoteCmd := &cobra.Command{
		Use:   "promote <repo-id>",
		Short: "Promote a pull-through proxy repository to a standalone hosted repository",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			res, err := loadClient().PromoteRepository(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if flagJSON {
				return printJSON(res)
			}
			fmt.Printf("Promoted %s (%s) to hosted -> %s\n", res.Name, res.Format, res.EndpointURL)
			return nil
		},
	}

	cmd.AddCommand(listCmd, createCmd, promoteCmd, deleteCmd)
	return cmd
}

func assetCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "asset", Short: "Upload and inspect repository assets"}

	var prefix string
	listCmd := &cobra.Command{
		Use:   "list <repo-id>",
		Short: "List assets in a repository",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			res, err := loadClient().ListAssets(cmd.Context(), args[0], prefix, 100)
			if err != nil {
				return err
			}
			if flagJSON {
				return printJSON(res)
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
			fmt.Fprintln(tw, "PATH\tSIZE\tSHA256")
			for _, a := range res.Items {
				fmt.Fprintf(tw, "%s\t%d\t%s\n", a.Path, a.SizeBytes, a.SHA256[:16])
			}
			return tw.Flush()
		},
	}
	listCmd.Flags().StringVar(&prefix, "prefix", "", "Path prefix filter")

	uploadCmd := &cobra.Command{
		Use:   "upload <repo-name> <remote-path> <local-file>",
		Short: "Upload a local file via the Nexus-compatible /repository/{repo}/{path} endpoint",
		Args:  cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			f, err := os.Open(args[2])
			if err != nil {
				return err
			}
			defer f.Close()
			if err := loadClient().UploadAsset(cmd.Context(), args[0], args[1], f, ""); err != nil {
				return err
			}
			fmt.Printf("Uploaded %s -> /repository/%s/%s\n", args[2], args[0], args[1])
			return nil
		},
	}

	cmd.AddCommand(listCmd, uploadCmd)
	return cmd
}

func migrationCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "migration", Short: "Migrate artifacts from Sonatype Nexus 3"}

	var name, baseURL, user, pass string
	addSrc := &cobra.Command{
		Use:   "add-source",
		Short: "Register a Nexus 3 migration source",
		RunE: func(cmd *cobra.Command, _ []string) error {
			res, err := loadClient().CreateMigrationSource(cmd.Context(), api.CreateMigrationSourceRequest{
				Name:     name,
				Driver:   "nexus3",
				BaseURL:  baseURL,
				Username: user,
				Password: pass,
			})
			if err != nil {
				return err
			}
			if flagJSON {
				return printJSON(res)
			}
			fmt.Printf("Registered Nexus 3 source %s (%s) -> %s\n", res.Name, res.ID, res.BaseURL)
			return nil
		},
	}
	addSrc.Flags().StringVar(&name, "name", "", "Source name")
	addSrc.Flags().StringVar(&baseURL, "base-url", "", "Nexus 3 base URL")
	addSrc.Flags().StringVar(&user, "username", "", "Nexus username")
	addSrc.Flags().StringVar(&pass, "password", "", "Nexus password")
	_ = addSrc.MarkFlagRequired("name")
	_ = addSrc.MarkFlagRequired("base-url")

	discoverCmd := &cobra.Command{
		Use:   "discover <source-id>",
		Short: "Discover repositories on a migration source",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			res, err := loadClient().DiscoverMigrationSource(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if flagJSON {
				return printJSON(res)
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
			fmt.Fprintln(tw, "NAME\tFORMAT\tTYPE\tSUPPORTED\tNOTE")
			for _, r := range res.Items {
				fmt.Fprintf(tw, "%s\t%s (%s)\t%s\t%v\t%s\n", r.Name, r.Format, r.RawFormat, r.Type, r.Supported, r.Unsupported)
			}
			return tw.Flush()
		},
	}

	var srcID, srcRepo, targetID string
	var dryRun bool
	startCmd := &cobra.Command{
		Use:   "start",
		Short: "Start a checksum-verified migration job",
		RunE: func(cmd *cobra.Command, _ []string) error {
			res, err := loadClient().StartMigrationJob(cmd.Context(), api.StartMigrationJobRequest{
				SourceID:       srcID,
				SourceRepoName: srcRepo,
				TargetRepoID:   targetID,
				DryRun:         dryRun,
			})
			if err != nil {
				return err
			}
			if flagJSON {
				return printJSON(res)
			}
			fmt.Printf("Started migration job %s (status=%s)\n", res.ID, res.Status)
			return nil
		},
	}
	startCmd.Flags().StringVar(&srcID, "source-id", "", "Migration source UUID")
	startCmd.Flags().StringVar(&srcRepo, "source-repo", "", "Source repository name in Nexus 3")
	startCmd.Flags().StringVar(&targetID, "target-repo-id", "", "Target hosted repository UUID in Arka")
	startCmd.Flags().BoolVar(&dryRun, "dry-run", false, "Discover and count assets without writing bytes")
	_ = startCmd.MarkFlagRequired("source-id")
	_ = startCmd.MarkFlagRequired("source-repo")
	_ = startCmd.MarkFlagRequired("target-repo-id")

	jobsCmd := &cobra.Command{
		Use:   "jobs",
		Short: "List recent migration jobs",
		RunE: func(cmd *cobra.Command, _ []string) error {
			res, err := loadClient().ListMigrationJobs(cmd.Context())
			if err != nil {
				return err
			}
			if flagJSON {
				return printJSON(res)
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
			fmt.Fprintln(tw, "JOB_ID\tSOURCE_REPO\tSTATUS\tDISCOVERED\tIMPORTED\tSKIPPED\tFAILED")
			for _, j := range res.Items {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%d\t%d\t%d\n",
					j.ID, j.SourceRepoName, j.Status, j.TotalDiscovered, j.ImportedCount, j.SkippedCount, j.FailedCount)
			}
			return tw.Flush()
		},
	}

	var provMode, provPrefix string
	var provDryRun, provAnon bool
	provisionCmd := &cobra.Command{
		Use:   "provision <source-id>",
		Short: "Batch-provision hosted or pull-through proxy repositories from a Nexus 3 source",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			res, err := loadClient().ProvisionFromMigrationSource(cmd.Context(), args[0], api.ProvisionFromSourceRequest{
				Mode:          provMode,
				NamePrefix:    provPrefix,
				AnonymousRead: provAnon,
				DryRun:        provDryRun,
			})
			if err != nil {
				return err
			}
			if flagJSON {
				return printJSON(res)
			}
			fmt.Printf("Provision (%s, dryRun=%v): created=%d planned=%d skipped=%d unsupported=%d failed=%d\n",
				res.Mode, res.DryRun, res.Created, res.Planned, res.Skipped, res.Unsupported, res.Failed)
			return nil
		},
	}
	provisionCmd.Flags().StringVar(&provMode, "mode", "hosted", "Provision mode: hosted or pull_through_proxy")
	provisionCmd.Flags().StringVar(&provPrefix, "prefix", "", "Optional target repository name prefix")
	provisionCmd.Flags().BoolVar(&provAnon, "anonymous-read", false, "Allow anonymous read on created repositories")
	provisionCmd.Flags().BoolVar(&provDryRun, "dry-run", false, "Preview provisioning plan without creating repositories")

	resumeCmd := &cobra.Command{
		Use:   "resume <job-id>",
		Short: "Resume a failed or canceled migration job from its continuation token",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			res, err := loadClient().ResumeMigrationJob(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if flagJSON {
				return printJSON(res)
			}
			fmt.Printf("Resumed migration job %s (status=%s)\n", res.ID, res.Status)
			return nil
		},
	}

	cmd.AddCommand(addSrc, discoverCmd, provisionCmd, startCmd, resumeCmd, jobsCmd)
	return cmd
}

func webhookCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "webhook", Short: "Manage domain event webhooks"}

	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List configured webhooks",
		RunE: func(cmd *cobra.Command, _ []string) error {
			res, err := loadClient().ListWebhooks(cmd.Context())
			if err != nil {
				return err
			}
			if flagJSON {
				return printJSON(res)
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
			fmt.Fprintln(tw, "ID\tNAME\tURL\tENABLED\tEVENTS")
			for _, w := range res.Items {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%v\t%v\n", w.ID, w.Name, w.URL, w.Enabled, w.Events)
			}
			return tw.Flush()
		},
	}

	var name, targetURL, secret string
	var events []string
	createCmd := &cobra.Command{
		Use:   "create",
		Short: "Create a webhook subscription",
		RunE: func(cmd *cobra.Command, _ []string) error {
			res, err := loadClient().CreateWebhook(cmd.Context(), api.CreateWebhookRequest{
				Name:   name,
				URL:    targetURL,
				Secret: secret,
				Events: events,
			})
			if err != nil {
				return err
			}
			if flagJSON {
				return printJSON(res)
			}
			fmt.Printf("Created webhook %s (%s) -> %s\n", res.Name, res.ID, res.URL)
			return nil
		},
	}
	createCmd.Flags().StringVar(&name, "name", "", "Webhook name")
	createCmd.Flags().StringVar(&targetURL, "url", "", "Target callback URL")
	createCmd.Flags().StringVar(&secret, "secret", "", "Optional HMAC-SHA256 signing secret")
	createCmd.Flags().StringSliceVar(&events, "event", []string{"*"}, "Event actions to subscribe to")
	_ = createCmd.MarkFlagRequired("name")
	_ = createCmd.MarkFlagRequired("url")

	deleteCmd := &cobra.Command{
		Use:   "delete <webhook-id>",
		Short: "Delete a webhook",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := loadClient().DeleteWebhook(cmd.Context(), args[0]); err != nil {
				return err
			}
			fmt.Printf("Deleted webhook %s\n", args[0])
			return nil
		},
	}

	cmd.AddCommand(listCmd, createCmd, deleteCmd)
	return cmd
}

func gcCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "gc", Short: "Storage garbage collection"}
	var dryRun bool
	var limit int
	runCmd := &cobra.Command{
		Use:   "run",
		Short: "Scan and reclaim unreferenced physical blobs",
		RunE: func(cmd *cobra.Command, _ []string) error {
			res, err := loadClient().RunBlobGC(cmd.Context(), dryRun, limit)
			if err != nil {
				return err
			}
			if flagJSON {
				return printJSON(res)
			}
			fmt.Printf("Blob GC (dryRun=%v): orphaned=%d deleted=%d reclaimedBytes=%d\n",
				res.DryRun, res.OrphanedBlobs, res.DeletedBlobs, res.ReclaimedBytes)
			return nil
		},
	}
	runCmd.Flags().BoolVar(&dryRun, "dry-run", true, "Preview orphaned blobs without deleting")
	runCmd.Flags().IntVar(&limit, "limit", 500, "Max blobs to process per pass")
	cmd.AddCommand(runCmd)
	return cmd
}
