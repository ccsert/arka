package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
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
	"github.com/ccsert/arka/internal/migration/artifactory"
	"github.com/ccsert/arka/internal/migration/harbor"
	"github.com/ccsert/arka/internal/migration/nexus3"
	"github.com/ccsert/arka/internal/observability"
	"github.com/ccsert/arka/internal/retention"
	scannerclient "github.com/ccsert/arka/internal/scanner/client"
	"github.com/ccsert/arka/internal/security"
	"github.com/ccsert/arka/internal/signing"
	"github.com/ccsert/arka/internal/spi"
	azurestore "github.com/ccsert/arka/internal/storage/azure"
	fsstore "github.com/ccsert/arka/internal/storage/fs"
	gcsstore "github.com/ccsert/arka/internal/storage/gcs"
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

func blobStoreRegistry() *spi.BlobStoreRegistry {
	registry := spi.NewBlobStoreRegistry()
	registry.MustRegisterWithIdentity("fs", fsstore.Factory, fsstore.BackendIdentity)
	registry.MustRegisterWithBackendAliases("s3", s3store.Factory, s3store.BackendIdentity, s3store.BackendAliases)
	registry.MustRegisterWithIdentity("azure_blob", azurestore.Factory, azurestore.BackendIdentity)
	registry.MustRegisterWithIdentity("gcs", gcsstore.Factory, gcsstore.BackendIdentity)
	return registry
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
			store, err := postgres.OpenWithBlobStoreRegistry(cmd.Context(), cfg.DatabaseURL, blobStoreRegistry())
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
	blobRegistry := blobStoreRegistry()
	pgStore, err := postgres.OpenWithBlobStoreRegistry(ctx, cfg.DatabaseURL, blobRegistry)
	if err != nil {
		return err
	}
	lifecycle := serverLifecycle{postgres: pgStore.Close}
	defer lifecycle.shutdown(cfg.ShutdownTimeout, 2*time.Second, 39*time.Second)

	if err := pgStore.Migrate(ctx); err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}

	// 2. Pluggable BlobStore registry + default storage pool.
	var poolCfg []byte
	switch cfg.StorageDriver {
	case "gcs":
		poolCfg, _ = json.Marshal(gcsstore.Config{
			Bucket: cfg.GCSBucket, Prefix: cfg.GCSPrefix, Endpoint: cfg.GCSEndpoint,
			AuthMode: cfg.GCSAuthMode, ServiceAccountJSON: cfg.GCSServiceAccountJSON,
		})
		if _, err := blobRegistry.Build(ctx, cfg.StorageDriver, poolCfg); err != nil {
			return fmt.Errorf("configure default GCS pool: %w", err)
		}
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
	needsBackendIdentity := blobRegistry.BackendIdentity(defaultPool.Driver, defaultPool.Config) == ""
	defaultBlobStore, err := blobRegistry.Build(ctx, defaultPool.Driver, defaultPool.Config)
	if err != nil {
		return fmt.Errorf("init default blob store: %w", err)
	}

	// A fresh default filesystem root may get created by Build.
	if needsBackendIdentity {
		if err := pgStore.RefreshPoolBackendIdentities(ctx); err != nil {
			return fmt.Errorf("refresh storage pool identities after bootstrap: %w", err)
		}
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
	migrationRegistry.MustRegister(artifactory.New())
	migrationRegistry.MustRegister(harbor.New())

	// 5. Micro-kernel + Enterprise + Observability composition root.
	metrics := observability.NewMetrics()
	metrics.SetJobQueueScraper(pgStore.AsyncJobQueueDepth)
	tracer := observability.NewTracer(cfg.OTELServiceName, cfg.OTLPEndpoint)
	lifecycle.tracer = tracer.Shutdown

	authSvc := auth.NewService(pgStore, cfg.AuthSigningKey, cfg.TokenTTL)
	oidcSvc := auth.NewOIDCService(authSvc, pgStore, pgStore, nil)
	ldapSvc := auth.NewLDAPService(pgStore, pgStore, pgStore)
	authSvc.SetLDAPAuthenticator(ldapSvc)
	bus := events.NewBus()

	webhookDispatcher := webhooks.NewDispatcher(pgStore, cfg.WebhookAllowPrivateNetworks)
	lifecycle.webhooks = webhookDispatcher.Shutdown
	webhookDispatcher.SetEnqueuer(pgStore)
	webhookDispatcher.Attach(bus)

	var kernel *core.Kernel
	securitySvc := security.NewService(pgStore, pgStore, func(ctx context.Context, id domain.PoolID) (spi.BlobStore, error) {
		return kernel.ResolveBlobStore(ctx, id)
	}, bus)
	securitySvc.SetSidecar(sidecar)
	securitySvc.SetLicenseObserver(metrics.RecordLicenseEvaluation)
	signingSvc := signing.NewService(pgStore)
	copyInventory, err := readMigrationCopyInventory(os.Getenv("ARKA_MIGRATION_COPY_INVENTORY"))
	if err != nil {
		return err
	}
	kernel = core.NewKernel(core.KernelOptions{
		MigrationCopyInventory: copyInventory,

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
	lifecycle.kernel = kernel.Shutdown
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
		Operations:        pgStore,
		ReplicaID:         cfg.ReplicaID,
		Webhooks:          webhookDispatcher,
		Retention:         retentionSvc,
		RetentionInterval: cfg.RetentionScheduleInterval,
		OIDC:              oidcSvc,
		WorkloadOIDC:      pgStore,
		LDAP:              ldapSvc,
		ConsoleDistDir:    cfg.ConsoleDistDir,
		DisableMetrics:    !cfg.MetricsEnabled,
		DedicatedMetrics:  cfg.MetricsListenAddr != "",
		MetricsAuthToken:  cfg.MetricsAuthToken,
	}
	configureNexus3Compatibility(cfg, kernel, &apiOptions)
	apiServer := httpapi.NewServer(apiOptions)

	worker := jobs.NewWorker(jobs.Options{
		ObserveAttempt:  metrics.ObserveJobAttempt,
		SecurityScanner: securitySvc, Store: pgStore, Maintenance: retentionSvc, Repositories: kernel, Webhooks: webhookDispatcher, Policies: pgStore,
		ReplicaID: cfg.ReplicaID, Concurrency: cfg.JobConcurrency, PollInterval: cfg.JobPollInterval, LeaseTTL: cfg.JobLeaseTTL,
		RetentionInterval: cfg.RetentionScheduleInterval, GCInterval: cfg.GCScheduleInterval,
	})
	lifecycle.worker = worker.Shutdown

	listenConfig := net.ListenConfig{}
	httpListener, err := listenConfig.Listen(ctx, "tcp", cfg.ListenAddr)
	if err != nil {
		return fmt.Errorf("listen on HTTP address %q: %w", cfg.ListenAddr, err)
	}
	lifecycle.http = &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           apiServer.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
	}

	serveErrors := make(chan error, 2)
	if metricsHandler := apiServer.DedicatedMetricsHandler(); metricsHandler != nil {
		metricsListener, err := listenConfig.Listen(ctx, "tcp", cfg.MetricsListenAddr)
		if err != nil {
			_ = httpListener.Close()
			return fmt.Errorf("listen on metrics address %q: %w", cfg.MetricsListenAddr, err)
		}
		lifecycle.metrics = &http.Server{
			Addr:              cfg.MetricsListenAddr,
			Handler:           metricsHandler,
			ReadHeaderTimeout: 10 * time.Second,
		}
		lifecycle.serve(lifecycle.metrics, metricsListener, serveErrors)
		slog.Info("arka metrics server listening", "addr", metricsListener.Addr())
	}

	if cfg.JobWorkerEnabled {
		worker.Start()
	}
	build := buildinfo.Current()
	lifecycle.serve(lifecycle.http, httpListener, serveErrors)
	slog.Info("arka server listening",
		"addr", httpListener.Addr(),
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

	select {
	case err := <-serveErrors:
		return err
	case <-ctx.Done():
		slog.Info("shutting down arka server cleanly")
		return nil
	}
}

type serverLifecycle struct {
	http, metrics                    *http.Server
	worker, webhooks, kernel, tracer func(context.Context) error
	postgres                         func()
	serving                          sync.WaitGroup
	stopping                         sync.WaitGroup
	requestsMu                       sync.Mutex
	activeRequests                   int
	requestsDone                     chan struct{}
}

func (s *serverLifecycle) serve(server *http.Server, listener net.Listener, serveErrors chan<- error) {
	next := server.Handler
	if next == nil {
		next = http.DefaultServeMux
	}
	server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.requestsMu.Lock()
		if s.requestsDone != nil {
			s.requestsMu.Unlock()
			http.Error(w, "server shutting down", http.StatusServiceUnavailable)
			return
		}
		s.activeRequests++
		s.requestsMu.Unlock()
		defer s.finishRequest()
		next.ServeHTTP(w, r)
	})
	s.serving.Go(func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErrors <- fmt.Errorf("serve on %s: %w", listener.Addr(), err)
		}
	})
}

func (s *serverLifecycle) finishRequest() {
	s.requestsMu.Lock()
	defer s.requestsMu.Unlock()
	s.activeRequests--
	if s.activeRequests == 0 && s.requestsDone != nil {
		close(s.requestsDone)
	}
}

func (s *serverLifecycle) stopRequests() <-chan struct{} {
	s.requestsMu.Lock()
	defer s.requestsMu.Unlock()
	s.requestsDone = make(chan struct{})
	if s.activeRequests == 0 {
		close(s.requestsDone)
	}
	return s.requestsDone
}

func (s *serverLifecycle) shutdown(httpBudget, metricsBudget, dependencyBudget time.Duration) {
	// Keep the full sequence within the 45-second Pod termination period.
	dependencyCtx, cancel := context.WithTimeout(context.Background(), dependencyBudget)
	defer cancel()
	worker := s.startShutdown(dependencyCtx, "job worker and scheduler", s.worker)
	shutdownPhase("HTTP", httpBudget, func(ctx context.Context) error { return shutdownHTTP(ctx, s.http) })
	shutdownPhase("metrics HTTP", metricsBudget, func(ctx context.Context) error { return shutdownHTTP(ctx, s.metrics) })
	requests := s.stopRequests()
	// Serve exits when its listener closes, while handlers may still be cleaning up.
	s.serving.Wait()
	s.drainDatabaseUsers(dependencyCtx, requests, worker)
	shutdownPhase("tracer", 2*time.Second, s.tracer)
	shutdownPhase("PostgreSQL", 3*time.Second, s.closePostgres)
}

func (s *serverLifecycle) drainDatabaseUsers(ctx context.Context, requests, worker <-chan struct{}) {
	// Let each stage use the remaining deadline while reserving time to start later stages.
	waitBeforeNextStage(ctx, worker, 6*time.Second)
	webhooks := s.startShutdown(ctx, "webhooks", s.webhooks)
	waitBeforeNextStage(ctx, webhooks, 4*time.Second)
	kernel := s.startShutdown(ctx, "kernel", s.kernel)
	for _, done := range []<-chan struct{}{worker, webhooks, kernel, requests} {
		if err := waitForShutdown(ctx, done); err != nil {
			slog.Error("arka database users exceeded the shutdown deadline", "err", err)
			// Dispatcher shutdown fences new database writes at its deadline
			// and joins any admitted attempt write before it returns.
			<-webhooks
			return
		}
	}
	s.stopping.Wait()
}

func (s *serverLifecycle) startShutdown(ctx context.Context, name string, shutdown func(context.Context) error) <-chan struct{} {
	done := make(chan struct{})
	if shutdown == nil {
		close(done)
		return done
	}
	s.stopping.Go(func() {
		defer close(done)
		if err := shutdown(ctx); err != nil {
			slog.Error("arka shutdown stage failed", "stage", name, "err", err)
		}
	})
	return done
}

func waitBeforeNextStage(ctx context.Context, done <-chan struct{}, reserve time.Duration) {
	deadline, _ := ctx.Deadline()
	stage, cancel := context.WithDeadline(ctx, deadline.Add(-reserve))
	defer cancel()
	_ = waitForShutdown(stage, done)
}

func waitForShutdown(ctx context.Context, done <-chan struct{}) error {
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func shutdownPhase(name string, budget time.Duration, shutdown func(context.Context) error) {
	if shutdown == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	if err := shutdown(ctx); err != nil {
		slog.Error("arka shutdown stage failed", "stage", name, "err", err)
	}
}

func shutdownHTTP(ctx context.Context, server *http.Server) error {
	if server == nil {
		return nil
	}
	if err := server.Shutdown(ctx); err != nil {
		return errors.Join(err, server.Close())
	}
	return nil
}

func (s *serverLifecycle) closePostgres(ctx context.Context) error {
	// pgxpool.Close waits for checked-out connections and does not accept a context.
	done := make(chan struct{})
	s.serving.Go(func() {
		s.postgres()
		close(done)
	})
	select {
	case <-done:
		s.serving.Wait()
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
