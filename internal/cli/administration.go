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
	var pathStyle, autoCreate, accelEnabled bool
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
		if result.Driver == "azure_blob" {
			switch result.AuthMode {
			case "", "shared_key":
				result.AccountKey = os.Getenv("ARKA_AZURE_ACCOUNT_KEY")
			case "sas":
				result.SASToken = os.Getenv("ARKA_AZURE_SAS_TOKEN")
			}
		}
		result.PathStyle = changedFlag(cmd, "path-style", &pathStyle)
		result.AutoCreateBucket = changedFlag(cmd, "auto-create-bucket", &autoCreate)
		result.FSAccelEnabled = changedFlag(cmd, "fs-accel-enabled", &accelEnabled)
		return result, nil
	})
	create.Flags().StringVar(&in.AuthMode, "auth-mode", "", "Object storage credential source")
	create.Flags().StringVar(&in.Driver, "driver", "fs", "Storage driver (fs, s3, azure_blob)")
	bindPoolFlags(create, &in.RootDir, &in.Endpoint, &in.PublicEndpoint, &in.Region, &in.Bucket, &in.IsDefault, &pathStyle, &autoCreate)
	bindAzurePoolFlags(create, &in.AccountName, &in.Container, &in.Prefix)
	bindFSAccelFlags(create, &accelEnabled, &in.FSAccelPrefix, &in.FSAccelHeader)
	return group("pools", "Manage blob storage pools", o.operation("list", "listStoragePools"), o.operation("get", "getStoragePool"), o.operation("usage", "getStoragePoolUsage"),
		create, o.poolUpdate(), o.operation("delete", "deleteStoragePool"), o.operation("test", "testStoragePool"))
}

func (o *options) poolUpdate() *cobra.Command {
	var name, root, endpoint, publicEndpoint, region, bucket, authMode string
	var accountName, container, prefix string
	var isDefault, pathStyle, autoCreate, replaceCredentials bool
	var replaceAzureKey, replaceAzureSAS, accelEnabled bool
	var accelPrefix, accelHeader string
	cmd := o.operationWithBody("update", "updateStoragePool", "", func(cmd *cobra.Command, _ []string) (any, error) {
		in := api.UpdateStoragePoolRequest{
			AuthMode: changedFlag(cmd, "auth-mode", &authMode),
			Name:     changedFlag(cmd, "name", &name), IsDefault: changedFlag(cmd, "default", &isDefault),
			RootDir: changedFlag(cmd, "root-dir", &root), Endpoint: changedFlag(cmd, "endpoint", &endpoint),
			PublicEndpoint: changedFlag(cmd, "public-endpoint", &publicEndpoint), Region: changedFlag(cmd, "region", &region),
			Bucket: changedFlag(cmd, "bucket", &bucket), PathStyle: changedFlag(cmd, "path-style", &pathStyle),
			AutoCreateBucket: changedFlag(cmd, "auto-create-bucket", &autoCreate),
			AccountName:      changedFlag(cmd, "account-name", &accountName),
			Container:        changedFlag(cmd, "container", &container), Prefix: changedFlag(cmd, "prefix", &prefix),
		}
		in.FSAccelEnabled = changedFlag(cmd, "fs-accel-enabled", &accelEnabled)
		in.FSAccelPrefix = changedFlag(cmd, "fs-accel-prefix", &accelPrefix)
		in.FSAccelHeader = changedFlag(cmd, "fs-accel-header", &accelHeader)
		if replaceCredentials {
			key, secret := os.Getenv("ARKA_S3_ACCESS_KEY"), os.Getenv("ARKA_S3_SECRET_KEY")
			if key == "" || secret == "" {
				return nil, fmt.Errorf("set ARKA_S3_ACCESS_KEY and ARKA_S3_SECRET_KEY to replace credentials")
			}
			in.AccessKey, in.SecretKey = &key, &secret
		}
		if replaceAzureKey && replaceAzureSAS {
			return nil, fmt.Errorf("select one Azure credential to replace")
		}
		if replaceAzureKey {
			key := os.Getenv("ARKA_AZURE_ACCOUNT_KEY")
			if key == "" {
				return nil, fmt.Errorf("set ARKA_AZURE_ACCOUNT_KEY to replace the Azure shared key")
			}
			in.AccountKey = &key
		}
		if replaceAzureSAS {
			token := os.Getenv("ARKA_AZURE_SAS_TOKEN")
			if token == "" {
				return nil, fmt.Errorf("set ARKA_AZURE_SAS_TOKEN to replace the Azure SAS credential")
			}
			in.SASToken = &token
		}
		return in, nil
	})
	cmd.Flags().StringVar(&authMode, "auth-mode", "", "Object storage credential source")
	cmd.Flags().StringVar(&name, "name", "", "Storage pool name")
	cmd.Flags().BoolVar(&replaceCredentials, "replace-credentials", false, "Replace S3 credentials using environment variables")
	cmd.Flags().BoolVar(&replaceAzureKey, "replace-azure-key", false, "Replace the Azure key from ARKA_AZURE_ACCOUNT_KEY")
	cmd.Flags().BoolVar(&replaceAzureSAS, "replace-azure-sas", false, "Replace the Azure SAS credential from ARKA_AZURE_SAS_TOKEN")
	bindPoolFlags(cmd, &root, &endpoint, &publicEndpoint, &region, &bucket, &isDefault, &pathStyle, &autoCreate)
	bindAzurePoolFlags(cmd, &accountName, &container, &prefix)
	bindFSAccelFlags(cmd, &accelEnabled, &accelPrefix, &accelHeader)
	return cmd
}

func bindPoolFlags(cmd *cobra.Command, root, endpoint, publicEndpoint, region, bucket *string, isDefault, pathStyle, autoCreate *bool) {
	cmd.Flags().StringVar(root, "root-dir", "", "Filesystem root directory")
	cmd.Flags().StringVar(endpoint, "endpoint", "", "S3 or Azure service endpoint")
	cmd.Flags().StringVar(publicEndpoint, "public-endpoint", "", "S3 presigning endpoint")
	cmd.Flags().StringVar(region, "region", "", "S3 region")
	cmd.Flags().StringVar(bucket, "bucket", "", "S3 bucket")
	cmd.Flags().BoolVar(isDefault, "default", false, "Use as the default pool")
	cmd.Flags().BoolVar(pathStyle, "path-style", true, "Use S3 path-style addressing")
	cmd.Flags().BoolVar(autoCreate, "auto-create-bucket", true, "Create the S3 bucket if missing")
}

func bindAzurePoolFlags(cmd *cobra.Command, account, container, prefix *string) {
	cmd.Flags().StringVar(account, "account-name", "", "Azure storage account name")
	cmd.Flags().StringVar(container, "container", "", "Existing Azure Blob container")
	cmd.Flags().StringVar(prefix, "prefix", "", "Azure Blob object prefix")
}

func bindFSAccelFlags(cmd *cobra.Command, enabled *bool, prefix, header *string) {
	cmd.Flags().BoolVar(enabled, "fs-accel-enabled", false, "Enable trusted-proxy filesystem downloads")
	cmd.Flags().StringVar(prefix, "fs-accel-prefix", "", "Internal URI prefix for X-Accel-Redirect")
	cmd.Flags().StringVar(header, "fs-accel-header", "", "X-Accel-Redirect or X-Sendfile")
}
