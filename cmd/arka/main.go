package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/buildinfo"
	"github.com/ccsert/arka/internal/config"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/events"
	"github.com/ccsert/arka/internal/formats/alpine"
	"github.com/ccsert/arka/internal/formats/ansible"
	"github.com/ccsert/arka/internal/formats/apt"
	"github.com/ccsert/arka/internal/formats/cargo"
	"github.com/ccsert/arka/internal/formats/cocoapods"
	"github.com/ccsert/arka/internal/formats/composer"
	"github.com/ccsert/arka/internal/formats/conan"
	"github.com/ccsert/arka/internal/formats/conda"
	"github.com/ccsert/arka/internal/formats/cran"
	"github.com/ccsert/arka/internal/formats/gitlfs"
	"github.com/ccsert/arka/internal/formats/golang"
	"github.com/ccsert/arka/internal/formats/helm"
	"github.com/ccsert/arka/internal/formats/hex"
	"github.com/ccsert/arka/internal/formats/huggingface"
	"github.com/ccsert/arka/internal/formats/maven"
	"github.com/ccsert/arka/internal/formats/npm"
	"github.com/ccsert/arka/internal/formats/nuget"
	"github.com/ccsert/arka/internal/formats/oci"
	"github.com/ccsert/arka/internal/formats/ohpm"
	"github.com/ccsert/arka/internal/formats/pub"
	"github.com/ccsert/arka/internal/formats/pypi"
	"github.com/ccsert/arka/internal/formats/raw"
	"github.com/ccsert/arka/internal/formats/rpm"
	"github.com/ccsert/arka/internal/formats/rubygems"
	"github.com/ccsert/arka/internal/formats/swift"
	"github.com/ccsert/arka/internal/formats/terraform"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/jobs"
	arkamigration "github.com/ccsert/arka/internal/migration/arka"
	"github.com/ccsert/arka/internal/migration/nexus3"
	"github.com/ccsert/arka/internal/observability"
	"github.com/ccsert/arka/internal/retention"
	scannerclient "github.com/ccsert/arka/internal/scanner/client"
	"github.com/ccsert/arka/internal/security"
	"github.com/ccsert/arka/internal/signing"
	"github.com/ccsert/arka/internal/spi"
	azurestore "github.com/ccsert/arka/internal/storage/azure"
	fsstore "github.com/ccsert/arka/internal/storage/fs"
	s3store "github.com/ccsert/arka/internal/storage/s3"
	"github.com/ccsert/arka/internal/store/postgres"
	"github.com/ccsert/arka/internal/webhooks"
	"github.com/spf13/cobra"
)

func main() {
	root := &cobra.Command{
		Use:     "arka",
		Short:   "Arka — cloud-native artifact registry with drop-in Nexus 3 compatibility",
		Version: buildinfo.Current().Version,
	}
	root.SetVersionTemplate("{{.Version}}\n")

	root.AddCommand(serveCmd(), migrateCmd(), openapiCmd())

	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func openapiCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "openapi",
		Short: "Export the Code-First OpenAPI 3.1 specification as JSON",
		RunE: func(_ *cobra.Command, _ []string) error {
			srv := httpapi.NewServer(httpapi.ServerOptions{})
			data, err := srv.OpenAPIJSON()
			if err != nil {
				return err
			}
			_, err = fmt.Println(string(data))
			return err
		},
	}
}

func migrateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "migrate",
		Short: "Run advisory-locked PostgreSQL schema migrations",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}
			store, err := postgres.Open(cmd.Context(), cfg.DatabaseURL)
			if err != nil {
				return err
			}
			defer store.Close()
			if err := store.Migrate(cmd.Context()); err != nil {
				return err
			}
			build := buildinfo.Current()
			slog.Info("database migrations applied cleanly", "version", build.Version, "commit", build.Commit, "buildDate", build.BuildDate)
			return nil
		},
	}
}

func serveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "serve",
		Short: "Start the Arka HTTP server (/api/v1 management + /repository/* Nexus-compatible data plane)",
		RunE: func(_ *cobra.Command, _ []string) error {
			return runServer()
		},
	}
}

func runServer() error {
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if err := core.ValidateOutboundTLS(); err != nil {
		return err
	}

	sidecar, err := scannerclient.New(cfg.ScannerURL, cfg.ScannerToken)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// 1. Single shared PostgreSQL pool + advisory-locked migrations.
	pgStore, err := postgres.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pgStore.Close()

	if err := pgStore.Migrate(ctx); err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}

	// 2. Pluggable BlobStore registry + default storage pool.
	blobRegistry := spi.NewBlobStoreRegistry()
	blobRegistry.MustRegister("fs", fsstore.Factory)
	blobRegistry.MustRegister("s3", s3store.Factory)
	blobRegistry.MustRegister("azure_blob", azurestore.Factory)

	var poolCfg []byte
	switch cfg.StorageDriver {
	case "azure_blob":
		poolCfg, _ = json.Marshal(azurestore.Config{
			AuthMode: cfg.AzureAuthMode, AccountName: cfg.AzureAccountName, Container: cfg.AzureContainer,
			Endpoint: cfg.AzureEndpoint, Prefix: cfg.AzurePrefix, AccountKey: cfg.AzureAccountKey, SASToken: cfg.AzureSASToken,
		})
		if _, err := blobRegistry.Build(ctx, cfg.StorageDriver, poolCfg); err != nil {
			return fmt.Errorf("configure default Azure Blob pool: %w", err)
		}
	case "s3":
		autoCreate := cfg.S3AutoCreateBucket
		poolCfg, _ = json.Marshal(s3store.Config{
			AuthMode:         cfg.S3AuthMode,
			Endpoint:         cfg.S3Endpoint,
			PublicEndpoint:   cfg.S3PublicEndpoint,
			Region:           cfg.S3Region,
			Bucket:           cfg.S3Bucket,
			AccessKey:        cfg.S3AccessKey,
			SecretKey:        cfg.S3SecretKey,
			PathStyle:        cfg.S3PathStyle,
			AutoCreateBucket: &autoCreate,
		})
	default:
		poolCfg, _ = json.Marshal(fsstore.Config{RootDir: cfg.StorageFSRoot})
	}

	defaultPool, err := pgStore.EnsureDefaultPool(ctx, domain.StoragePool{
		Name:      "default",
		Driver:    cfg.StorageDriver,
		Config:    poolCfg,
		IsDefault: true,
	})
	if err != nil {
		return err
	}
	defaultBlobStore, err := blobRegistry.Build(ctx, defaultPool.Driver, defaultPool.Config)
	if err != nil {
		return fmt.Errorf("init default blob store: %w", err)
	}

	// 3. Pluggable FormatDriver registry (add new formats here — zero core switches!).
	formatRegistry := spi.NewFormatRegistry()
	formatRegistry.MustRegister(raw.New())
	formatRegistry.MustRegister(maven.New())
	formatRegistry.MustRegister(npm.New())
	formatRegistry.MustRegister(pypi.New())
	formatRegistry.MustRegister(oci.New())
	formatRegistry.MustRegister(golang.New())
	formatRegistry.MustRegister(cargo.New())
	formatRegistry.MustRegister(helm.New())
	formatRegistry.MustRegister(conan.New())
	formatRegistry.MustRegister(nuget.New())
	formatRegistry.MustRegister(apt.New())
	formatRegistry.MustRegister(rpm.New())
	formatRegistry.MustRegister(composer.New())
	formatRegistry.MustRegister(rubygems.New())
	formatRegistry.MustRegister(huggingface.New())
	formatRegistry.MustRegister(pub.New())
	formatRegistry.MustRegister(gitlfs.New())
	formatRegistry.MustRegister(ohpm.New())
	formatRegistry.MustRegister(terraform.New())
	formatRegistry.MustRegister(conda.New())
	formatRegistry.MustRegister(alpine.New())
	formatRegistry.MustRegister(ansible.New())
	formatRegistry.MustRegister(cocoapods.New())
	formatRegistry.MustRegister(cran.New())
	formatRegistry.MustRegister(hex.New())
	formatRegistry.MustRegister(swift.New())

	// 4. Pluggable MigrationSource registry (Nexus 3 first-class driver).
	migrationRegistry := spi.NewMigrationSourceRegistry()
	migrationRegistry.MustRegister(nexus3.New())
	migrationRegistry.MustRegister(arkamigration.New())

	// 5. Micro-kernel + Enterprise + Observability composition root.
	metrics := observability.NewMetrics()
	metrics.SetJobQueueScraper(pgStore.AsyncJobQueueDepth)
	tracer := observability.NewTracer(cfg.OTELServiceName, cfg.OTLPEndpoint)

	authSvc := auth.NewService(pgStore, cfg.AuthSigningKey, cfg.TokenTTL)
	oidcSvc := auth.NewOIDCService(authSvc, pgStore, pgStore, nil)
	ldapSvc := auth.NewLDAPService(pgStore, pgStore, pgStore)
	authSvc.SetLDAPAuthenticator(ldapSvc)
	bus := events.NewBus()

	webhookDispatcher := webhooks.NewDispatcher(pgStore, nil)
	webhookDispatcher.SetEnqueuer(pgStore)
	webhookDispatcher.Attach(bus)

	var kernel *core.Kernel
	securitySvc := security.NewService(pgStore, pgStore, func(ctx context.Context, id domain.PoolID) (spi.BlobStore, error) {
		return kernel.ResolveBlobStore(ctx, id)
	}, bus)
	securitySvc.SetSidecar(sidecar)
	securitySvc.SetLicenseObserver(metrics.RecordLicenseEvaluation)
	signingSvc := signing.NewService(pgStore)
	kernel = core.NewKernel(core.KernelOptions{
		DownloadGuard:    securitySvc,
		MetadataSigner:   signingSvc,
		Store:            pgStore,
		Formats:          formatRegistry,
		BlobStores:       blobRegistry,
		MigrationDrivers: migrationRegistry,
		Auth:             authSvc,
		Events:           bus,
		BaseURL:          cfg.BaseURL,
		DefaultPoolID:    defaultPool.ID,
		DefaultBlobStore: defaultBlobStore,
		JobEnqueuer:      pgStore,
		Metrics:          metrics,
		Tracer:           tracer,
		Presign: core.PresignConfig{
			Enabled:  cfg.StoragePresignRedirect,
			TTL:      cfg.StoragePresignTTL,
			MinBytes: cfg.StoragePresignMinBytes,
		},
	})
	kernel.ConfigureStoredEgress(pgStore)

	securitySvc.Attach(bus)
	retentionSvc := retention.NewService(pgStore, pgStore, pgStore, kernel.ResolveBlobStore, bus)
	retentionSvc.SetLocker(pgStore)
	retentionSvc.SetSemanticRuntime(kernel)

	if err := kernel.BootstrapAdmin(ctx, cfg.BootstrapAdmin, cfg.BootstrapPass); err != nil {
		return fmt.Errorf("bootstrap admin user: %w", err)
	}

	apiOptions := httpapi.ServerOptions{
		Hardening:         cfg.Hardening,
		DistributionHosts: cfg.DistributionHosts,
		Kernel:            kernel,
		Enterprise:        pgStore,
		Security:          pgStore, SecurityService: securitySvc, SigningService: signingSvc,
		Operations:       pgStore,
		ReplicaID:        cfg.ReplicaID,
		Webhooks:         webhookDispatcher,
		Retention:        retentionSvc,
		OIDC:             oidcSvc,
		LDAP:             ldapSvc,
		ConsoleDistDir:   cfg.ConsoleDistDir,
		DisableMetrics:   !cfg.MetricsEnabled || cfg.MetricsListenAddr != "",
		MetricsAuthToken: cfg.MetricsAuthToken,
	}
	configureNexus3Compatibility(cfg, kernel, &apiOptions)
	apiServer := httpapi.NewServer(apiOptions)

	worker := jobs.NewWorker(jobs.Options{
		ObserveAttempt:  metrics.ObserveJobAttempt,
		SecurityScanner: securitySvc, Store: pgStore, Maintenance: retentionSvc, Repositories: kernel, Webhooks: webhookDispatcher, Policies: pgStore,
		ReplicaID: cfg.ReplicaID, Concurrency: cfg.JobConcurrency, PollInterval: cfg.JobPollInterval, LeaseTTL: cfg.JobLeaseTTL,
		RetentionInterval: cfg.RetentionScheduleInterval, GCInterval: cfg.GCScheduleInterval,
	})
	if cfg.JobWorkerEnabled {
		worker.Start()
	}

	httpSrv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           apiServer.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
	}

	var metricsSrv *http.Server
	if cfg.MetricsEnabled && cfg.MetricsListenAddr != "" {
		mMux := http.NewServeMux()
		mMux.Handle("/metrics", metrics.Handler())
		metricsSrv = &http.Server{
			Addr:              cfg.MetricsListenAddr,
			Handler:           mMux,
			ReadHeaderTimeout: 10 * time.Second,
		}
		go func() {
			slog.Info("arka metrics server listening", "addr", cfg.MetricsListenAddr)
			if err := metricsSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				slog.Error("metrics server error", "err", err)
			}
		}()
	}

	errCh := make(chan error, 1)
	build := buildinfo.Current()
	go func() {
		slog.Info("arka server listening",
			"addr", cfg.ListenAddr,
			"version", build.Version,
			"commit", build.Commit,
			"buildDate", build.BuildDate,
			"baseUrl", cfg.BaseURL,
			"storageDriver", cfg.StorageDriver,
			"presignRedirect", cfg.StoragePresignRedirect,
			"metricsEnabled", cfg.MetricsEnabled,
			"tracingEnabled", tracer.Enabled(),
			"formats", len(formatRegistry.Descriptors()),
		)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	var serveErr error
	select {
	case serveErr = <-errCh:
	case <-ctx.Done():
		slog.Info("shutting down arka server cleanly")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()

	// Stop HTTP before draining workers and other services that use PostgreSQL.
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		slog.Error("http shutdown error", "err", err)
	}
	if metricsSrv != nil {
		if err := metricsSrv.Shutdown(shutdownCtx); err != nil {
			slog.Error("metrics server shutdown error", "err", err)
		}
	}
	if err := worker.Shutdown(shutdownCtx); err != nil {
		slog.Error("job worker shutdown error", "err", err)
		_ = worker.Shutdown(context.Background())
	}
	if err := kernel.Shutdown(shutdownCtx); err != nil {
		slog.Error("kernel background shutdown error", "err", err)
	}
	if err := webhookDispatcher.Shutdown(shutdownCtx); err != nil {
		slog.Error("webhook dispatcher shutdown error", "err", err)
	}
	if err := tracer.Shutdown(shutdownCtx); err != nil {
		slog.Error("tracer shutdown error", "err", err)
	}
	return serveErr
}
