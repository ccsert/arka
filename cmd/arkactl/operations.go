package main

import (
	"context"
	"fmt"
	"os"

	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
	"github.com/spf13/cobra"
)

func readyCmd() *cobra.Command {
	return &cobra.Command{Use: "ready", Short: "Check server readiness", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out, err := loadClient().Ready(cmd.Context())
			if out.Status == "" {
				return err
			}
			if flagJSON {
				if encodeErr := printJSON(out); encodeErr != nil {
					return encodeErr
				}
			} else {
				fmt.Printf("%s (%s, %s)\n", out.Status, out.Version, out.ReplicaID)
				for _, check := range out.Checks {
					fmt.Printf("%s\t%s\t%dms\t%s\n", check.Name, check.Status, check.LatencyMs, check.Message)
				}
			}
			return err
		}}
}

func poolsCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "pools", Short: "Manage blob storage pools"}
	cmd.AddCommand(&cobra.Command{Use: "list", Short: "List storage pools", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out, err := loadClient().ListStoragePools(cmd.Context())
			if err != nil {
				return err
			}
			if flagJSON {
				return printJSON(out)
			}
			for _, pool := range out.Items {
				printPool(pool)
			}
			return nil
		}})
	cmd.AddCommand(poolCreateCmd(), poolUpdateCmd())
	cmd.AddCommand(&cobra.Command{Use: "get ID", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return outputPool(loadClient().GetStoragePool(cmd.Context(), args[0]))
		}})
	cmd.AddCommand(&cobra.Command{Use: "test ID", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			out, err := loadClient().TestStoragePool(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if flagJSON {
				if err := printJSON(out); err != nil {
					return err
				}
			} else {
				fmt.Printf("%s\t%dms\t%s\n", out.Driver, out.LatencyMs, out.Message)
			}
			if !out.OK {
				return fmt.Errorf("storage pool connectivity check failed")
			}
			return nil
		}})
	cmd.AddCommand(&cobra.Command{Use: "delete ID", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := loadClient().DeleteStoragePool(cmd.Context(), args[0]); err != nil {
				return err
			}
			if flagJSON {
				return printJSON(struct {
					ID string `json:"id"`
				}{args[0]})
			}
			fmt.Println(args[0])
			return nil
		}})
	return cmd
}

func poolCreateCmd() *cobra.Command {
	var in api.CreateStoragePoolRequest
	var pathStyle, autoCreate bool
	cmd := &cobra.Command{Use: "create NAME", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in.Name = args[0]
			if in.Driver == "s3" {
				in.AccessKey = os.Getenv("ARKA_S3_ACCESS_KEY")
				in.SecretKey = os.Getenv("ARKA_S3_SECRET_KEY")
			}
			in.PathStyle = changedPoolFlag(cmd, "path-style", &pathStyle)
			in.AutoCreateBucket = changedPoolFlag(cmd, "auto-create-bucket", &autoCreate)
			return outputPool(loadClient().CreateStoragePool(cmd.Context(), in))
		}}
	cmd.Flags().StringVar(&in.Driver, "driver", "fs", "Storage driver (fs or s3; S3 credentials read from ARKA_S3_ACCESS_KEY and ARKA_S3_SECRET_KEY)")
	bindPoolFlags(cmd, &in.RootDir, &in.Endpoint, &in.PublicEndpoint, &in.Region, &in.Bucket, &in.IsDefault, &pathStyle, &autoCreate)
	return cmd
}

func poolUpdateCmd() *cobra.Command {
	var name, root, endpoint, publicEndpoint, region, bucket string
	var isDefault, pathStyle, autoCreate, replaceCredentials bool
	cmd := &cobra.Command{Use: "update ID", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in := api.UpdateStoragePoolRequest{
				Name: changedPoolFlag(cmd, "name", &name), IsDefault: changedPoolFlag(cmd, "default", &isDefault),
				RootDir: changedPoolFlag(cmd, "root-dir", &root), Endpoint: changedPoolFlag(cmd, "endpoint", &endpoint),
				PublicEndpoint: changedPoolFlag(cmd, "public-endpoint", &publicEndpoint), Region: changedPoolFlag(cmd, "region", &region),
				Bucket: changedPoolFlag(cmd, "bucket", &bucket), PathStyle: changedPoolFlag(cmd, "path-style", &pathStyle),
				AutoCreateBucket: changedPoolFlag(cmd, "auto-create-bucket", &autoCreate),
			}
			if replaceCredentials {
				key, secret := os.Getenv("ARKA_S3_ACCESS_KEY"), os.Getenv("ARKA_S3_SECRET_KEY")
				if key == "" || secret == "" {
					return fmt.Errorf("set ARKA_S3_ACCESS_KEY and ARKA_S3_SECRET_KEY to replace credentials")
				}
				in.AccessKey, in.SecretKey = &key, &secret
			}
			return outputPool(loadClient().UpdateStoragePool(cmd.Context(), args[0], in))
		}}
	cmd.Flags().StringVar(&name, "name", "", "Storage pool name")
	cmd.Flags().BoolVar(&replaceCredentials, "replace-credentials", false, "Replace S3 credentials using environment variables")
	bindPoolFlags(cmd, &root, &endpoint, &publicEndpoint, &region, &bucket, &isDefault, &pathStyle, &autoCreate)
	return cmd
}

func bindPoolFlags(cmd *cobra.Command, root, endpoint, publicEndpoint, region, bucket *string, isDefault, pathStyle, autoCreate *bool) {
	cmd.Flags().StringVar(root, "root-dir", "", "Filesystem root directory")
	cmd.Flags().StringVar(endpoint, "endpoint", "", "S3 endpoint")
	cmd.Flags().StringVar(publicEndpoint, "public-endpoint", "", "S3 presigning endpoint")
	cmd.Flags().StringVar(region, "region", "", "S3 region")
	cmd.Flags().StringVar(bucket, "bucket", "", "S3 bucket")
	cmd.Flags().BoolVar(isDefault, "default", false, "Use as the default pool")
	cmd.Flags().BoolVar(pathStyle, "path-style", true, "Use S3 path-style addressing")
	cmd.Flags().BoolVar(autoCreate, "auto-create-bucket", true, "Create the S3 bucket if missing")
}

func changedPoolFlag[T any](cmd *cobra.Command, flag string, value *T) *T {
	if cmd.Flags().Changed(flag) {
		return value
	}
	return nil
}

func outputPool(out api.StoragePool, err error) error {
	if err != nil {
		return err
	}
	if flagJSON {
		return printJSON(out)
	}
	printPool(out)
	return nil
}

func printPool(out api.StoragePool) {
	fmt.Printf("%s\t%s\t%s\tdefault=%t\t%d repositories\t%d bytes\n",
		out.ID, out.Name, out.Driver, out.IsDefault, out.RepositoryCount, out.TotalBytes)
}

func jobsCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "jobs", Short: "Manage durable background jobs"}
	var filter client.JobFilter
	list := &cobra.Command{Use: "list", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out, err := loadClient().ListJobs(cmd.Context(), filter)
			if err != nil {
				return err
			}
			if flagJSON {
				return printJSON(out)
			}
			for _, job := range out.Items {
				printJob(job)
			}
			return nil
		}}
	list.Flags().StringVar(&filter.Kind, "kind", "", "Filter by job kind")
	list.Flags().StringVar(&filter.Status, "status", "", "Filter by job status")
	list.Flags().StringVar(&filter.RepoID, "repo-id", "", "Filter by repository ID")
	list.Flags().IntVar(&filter.Limit, "limit", 50, "Maximum results")
	list.Flags().IntVar(&filter.Offset, "offset", 0, "Result offset")

	var in api.EnqueueJobRequest
	enqueue := &cobra.Command{Use: "enqueue KIND", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in.Kind = args[0]
			return outputJob(loadClient().EnqueueJob(cmd.Context(), in))
		}}
	enqueue.Flags().StringVar(&in.RepoID, "repo-id", "", "Target repository ID for retention or metadata reindex")
	enqueue.Flags().IntVar(&in.MaxAttempts, "max-attempts", 0, "Maximum attempts, server default when omitted")
	enqueue.Flags().IntVar(&in.Limit, "limit", 0, "Maximum blob GC batch size")
	enqueue.Flags().BoolVar(&in.DryRun, "dry-run", false, "Simulate retention or blob GC")
	cmd.AddCommand(list, enqueue, jobIDCmd("get", (*client.Client).GetJob),
		jobIDCmd("retry", (*client.Client).RetryJob), jobIDCmd("cancel", (*client.Client).CancelJob))
	return cmd
}

func jobIDCmd(verb string, action func(*client.Client, context.Context, string) (api.AsyncJob, error)) *cobra.Command {
	return &cobra.Command{Use: verb + " ID", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return outputJob(action(loadClient(), cmd.Context(), args[0]))
		}}
}

func outputJob(out api.AsyncJob, err error) error {
	if err != nil {
		return err
	}
	if flagJSON {
		return printJSON(out)
	}
	printJob(out)
	return nil
}

func printJob(job api.AsyncJob) {
	fmt.Printf("%s\t%s\t%s\t%d/%d\n", job.ID, job.Kind, job.Status, job.Attempts, job.MaxAttempts)
}
