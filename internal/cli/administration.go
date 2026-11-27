package cli

import (
	"fmt"
	"os"

	"github.com/ccsert/arka/pkg/api"
	"github.com/spf13/cobra"
)

func (o *options) ready() *cobra.Command {
	return &cobra.Command{
		Use: "ready", Short: "Check server readiness", Args: cobra.NoArgs,
		Annotations: map[string]string{OperationAnnotation: "getReadiness"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := o.newClient(cmd)
			if err != nil {
				return err
			}
			out, err := c.GetReadiness(cmd.Context())
			if out.Status == "" {
				return err
			}
			if o.json {
				if encodeErr := printJSON(cmd, out); encodeErr != nil {
					return encodeErr
				}
				return err
			}
			w := table(cmd)
			fmt.Fprintf(w, "%s (%s, %s)\n", out.Status, out.Version, out.ReplicaID)
			for _, check := range out.Checks {
				fmt.Fprintf(w, "%s\t%s\t%dms\t%s\n", check.Name, check.Status, check.LatencyMs, check.Message)
			}
			if printErr := w.Flush(); printErr != nil {
				return printErr
			}
			return err
		},
	}
}

func (o *options) gcRun() *cobra.Command {
	var in api.BlobGCRequest
	cmd := o.operationWithBody("run", "runBlobGC", "", func(_ *cobra.Command, _ []string) (any, error) {
		return in, nil
	})
	cmd.Flags().BoolVar(&in.DryRun, "dry-run", true, "Preview garbage collection without deleting")
	cmd.Flags().IntVar(&in.Limit, "limit", 500, "Maximum blobs to process")
	return cmd
}

func (o *options) jobs() *cobra.Command {
	var in api.EnqueueJobRequest
	enqueue := o.operationWithBody("enqueue", "enqueueJob", "kind", func(_ *cobra.Command, args []string) (any, error) {
		if len(args) != 1 {
			return nil, fmt.Errorf("provide the job kind or a JSON body")
		}
		result := in
		result.Kind = args[0]
		return result, nil
	})
	enqueue.Flags().StringVar(&in.RepoID, "repo-id", "", "Target repository ID")
	enqueue.Flags().IntVar(&in.MaxAttempts, "max-attempts", 0, "Maximum job attempts")
	enqueue.Flags().IntVar(&in.Limit, "limit", 0, "Maximum blob GC batch size")
	enqueue.Flags().BoolVar(&in.DryRun, "dry-run", false, "Simulate retention or garbage collection")
	return group("jobs", "Manage background jobs", o.operation("list", "listJobs"), o.operation("get", "getJob"),
		enqueue, o.operation("retry", "retryJob"), o.operation("cancel", "cancelJob"))
}

func (o *options) pools() *cobra.Command {
	var in api.CreateStoragePoolRequest
	var pathStyle, autoCreate bool
	create := o.operationWithBody("create", "createStoragePool", "name", func(cmd *cobra.Command, args []string) (any, error) {
		if len(args) != 1 {
			return nil, fmt.Errorf("provide the pool name or a JSON body")
		}
		result := in
		result.Name = args[0]
		if result.Driver == "s3" && result.AuthMode != "aws_default" {
			result.AccessKey = os.Getenv("ARKA_S3_ACCESS_KEY")
			result.SecretKey = os.Getenv("ARKA_S3_SECRET_KEY")
		}
		result.PathStyle = changedFlag(cmd, "path-style", &pathStyle)
		result.AutoCreateBucket = changedFlag(cmd, "auto-create-bucket", &autoCreate)
		return result, nil
	})
	create.Flags().StringVar(&in.AuthMode, "auth-mode", "", "S3 credential source (static or aws_default)")
	create.Flags().StringVar(&in.Driver, "driver", "fs", "Storage driver (fs or s3)")
	bindPoolFlags(create, &in.RootDir, &in.Endpoint, &in.PublicEndpoint, &in.Region, &in.Bucket, &in.IsDefault, &pathStyle, &autoCreate)
	return group("pools", "Manage blob storage pools", o.operation("list", "listStoragePools"), o.operation("get", "getStoragePool"), o.operation("usage", "getStoragePoolUsage"),
		create, o.poolUpdate(), o.operation("delete", "deleteStoragePool"), o.operation("test", "testStoragePool"))
}

func (o *options) poolUpdate() *cobra.Command {
	var name, root, endpoint, publicEndpoint, region, bucket, authMode string
	var isDefault, pathStyle, autoCreate, replaceCredentials bool
	cmd := o.operationWithBody("update", "updateStoragePool", "", func(cmd *cobra.Command, _ []string) (any, error) {
		in := api.UpdateStoragePoolRequest{
			AuthMode: changedFlag(cmd, "auth-mode", &authMode),
			Name:     changedFlag(cmd, "name", &name), IsDefault: changedFlag(cmd, "default", &isDefault),
			RootDir: changedFlag(cmd, "root-dir", &root), Endpoint: changedFlag(cmd, "endpoint", &endpoint),
			PublicEndpoint: changedFlag(cmd, "public-endpoint", &publicEndpoint), Region: changedFlag(cmd, "region", &region),
			Bucket: changedFlag(cmd, "bucket", &bucket), PathStyle: changedFlag(cmd, "path-style", &pathStyle),
			AutoCreateBucket: changedFlag(cmd, "auto-create-bucket", &autoCreate),
		}
		if replaceCredentials {
			key, secret := os.Getenv("ARKA_S3_ACCESS_KEY"), os.Getenv("ARKA_S3_SECRET_KEY")
			if key == "" || secret == "" {
				return nil, fmt.Errorf("set ARKA_S3_ACCESS_KEY and ARKA_S3_SECRET_KEY to replace credentials")
			}
			in.AccessKey, in.SecretKey = &key, &secret
		}
		return in, nil
	})
	cmd.Flags().StringVar(&authMode, "auth-mode", "", "S3 credential source (static or aws_default)")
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
