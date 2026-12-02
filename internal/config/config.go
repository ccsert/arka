package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	credentialcrypto "github.com/ccsert/arka/internal/security/crypto"
)

// Config holds all runtime settings for the Arka server.
type Config struct {
	Nexus3CompatEnabled       bool
	Hardening                 HTTPHardening
	DistributionHosts         DistributionHostRoutes
	ListenAddr                string
	BaseURL                   string
	DatabaseURL               string
	StorageDriver             string
	StorageFSRoot             string
	S3AuthMode                string
	S3Endpoint                string
	S3PublicEndpoint          string
	S3Region                  string
	S3Bucket                  string
	S3AccessKey               string
	S3SecretKey               string
	S3PathStyle               bool
	S3AutoCreateBucket        bool
	GCSBucket                 string
	GCSPrefix                 string
	GCSEndpoint               string
	GCSAuthMode               string
	GCSServiceAccountJSON     string
	AzureAuthMode             string
	AzureAccountName          string
	AzureContainer            string
	AzureEndpoint             string
	AzurePrefix               string
	AzureAccountKey           string
	AzureSASToken             string
	StoragePresignRedirect    bool
	StoragePresignTTL         time.Duration
	StoragePresignMinBytes    int64
	MetricsEnabled            bool
	MetricsListenAddr         string
	MetricsAuthToken          string
	OTLPEndpoint              string
	OTELServiceName           string
	AuthSigningKey            string
	TokenTTL                  time.Duration
	BootstrapAdmin            string
	BootstrapPass             string
	ConsoleDistDir            string
	ShutdownTimeout           time.Duration
	MaxUploadBytes            int64
	ReplicaID                 string
	ScannerURL, ScannerToken  string
	JobWorkerEnabled          bool
	JobConcurrency            int
	JobPollInterval           time.Duration
	JobLeaseTTL               time.Duration
	RetentionScheduleInterval time.Duration
	GCScheduleInterval        time.Duration

	WebhookAllowPrivateNetworks bool
}

func Load() (Config, error) {
	presignTTL, err := envDurationOr("ARKA_STORAGE_PRESIGN_TTL", 5*time.Minute)
	if err != nil {
		return Config{}, fmt.Errorf("invalid ARKA_STORAGE_PRESIGN_TTL: %w", err)
	}
	if presignTTL < 10*time.Second {
		presignTTL = 10 * time.Second
	}
	presignMinBytes, err := envInt64Or("ARKA_STORAGE_PRESIGN_MIN_BYTES", 0)
	if err != nil || presignMinBytes < 0 {
		return Config{}, fmt.Errorf("invalid ARKA_STORAGE_PRESIGN_MIN_BYTES")
	}
	jobConcurrency, err := envIntOr("ARKA_JOB_CONCURRENCY", 2)
	if err != nil || jobConcurrency < 1 {
		return Config{}, fmt.Errorf("invalid ARKA_JOB_CONCURRENCY")
	}
	jobPollInterval, err := envDurationOr("ARKA_JOB_POLL_INTERVAL", time.Second)
	if err != nil || jobPollInterval < 100*time.Millisecond {
		return Config{}, fmt.Errorf("invalid ARKA_JOB_POLL_INTERVAL")
	}
	jobLeaseTTL, err := envDurationOr("ARKA_JOB_LEASE_TTL", 2*time.Minute)
	if err != nil || jobLeaseTTL < 10*time.Second {
		return Config{}, fmt.Errorf("invalid ARKA_JOB_LEASE_TTL")
	}
	retentionSchedInterval, err := envDurationOr("ARKA_RETENTION_SCHEDULE_INTERVAL", time.Hour)
	if err != nil || retentionSchedInterval < 0 {
		return Config{}, fmt.Errorf("invalid ARKA_RETENTION_SCHEDULE_INTERVAL")
	}
	gcSchedInterval, err := envDurationOr("ARKA_GC_SCHEDULE_INTERVAL", 6*time.Hour)
	if err != nil || gcSchedInterval < 0 {
		return Config{}, fmt.Errorf("invalid ARKA_GC_SCHEDULE_INTERVAL")
	}
	defaultReplicaID, _ := os.Hostname()
	if strings.TrimSpace(defaultReplicaID) == "" {
		defaultReplicaID = "arka-replica"
	}

	hardening, err := loadHTTPHardening()
	if err != nil {
		return Config{}, err
	}
	distributionHosts, err := loadDistributionHostRoutes(os.Getenv("ARKA_OCI_HOST_ROUTES"))
	if err != nil {
		return Config{}, err
	}
	var compat bool
	if v := strings.TrimSpace(os.Getenv("ARKA_NEXUS3_COMPAT_ENABLED")); v != "" {
		switch v {
		case "true":
			compat = true
		case "false":
		default:
			return Config{}, fmt.Errorf("ARKA_NEXUS3_COMPAT_ENABLED must be true or false")
		}
	}
	webhookNetworks := envOr("ARKA_WEBHOOK_ALLOW_PRIVATE_NETWORKS", "false")
	if webhookNetworks != "true" && webhookNetworks != "false" {
		return Config{}, fmt.Errorf("ARKA_WEBHOOK_ALLOW_PRIVATE_NETWORKS must be true or false")
	}
	metricsRequireAuth, err := strconv.ParseBool(envOr("ARKA_METRICS_REQUIRE_AUTH", "false"))
	if err != nil {
		return Config{}, fmt.Errorf("invalid ARKA_METRICS_REQUIRE_AUTH: expected a boolean")
	}
	metricsToken := strings.TrimSpace(os.Getenv("ARKA_METRICS_AUTH_TOKEN"))
	if metricsRequireAuth && metricsToken == "" {
		return Config{}, fmt.Errorf("ARKA_METRICS_AUTH_TOKEN must be non-empty when ARKA_METRICS_REQUIRE_AUTH is enabled")
	}
	cfg := Config{
		Nexus3CompatEnabled:       compat,
		Hardening:                 hardening,
		DistributionHosts:         distributionHosts,
		ListenAddr:                envOr("ARKA_LISTEN_ADDR", ":8080"),
		BaseURL:                   strings.TrimRight(envOr("ARKA_BASE_URL", "http://localhost:8080"), "/"),
		DatabaseURL:               envOr("ARKA_DATABASE_URL", "postgres://arka:arka-dev-password@localhost:5439/arka?sslmode=disable"),
		StorageDriver:             strings.ToLower(envOr("ARKA_STORAGE_DRIVER", "fs")),
		StorageFSRoot:             envOr("ARKA_STORAGE_FS_ROOT", ".arka-data/blobs"),
		S3AuthMode:                envOr("ARKA_S3_AUTH_MODE", "static"),
		S3Endpoint:                os.Getenv("ARKA_S3_ENDPOINT"),
		S3PublicEndpoint:          strings.TrimSpace(os.Getenv("ARKA_S3_PUBLIC_ENDPOINT")),
		S3Region:                  envOr("ARKA_S3_REGION", "us-east-1"),
		S3Bucket:                  envOr("ARKA_S3_BUCKET", "arka-blobs"),
		S3AccessKey:               os.Getenv("ARKA_S3_ACCESS_KEY"),
		S3SecretKey:               os.Getenv("ARKA_S3_SECRET_KEY"),
		S3PathStyle:               envOr("ARKA_S3_PATH_STYLE", "true") == "true",
		S3AutoCreateBucket:        envOr("ARKA_S3_AUTO_CREATE_BUCKET", "true") == "true",
		GCSBucket:                 os.Getenv("ARKA_GCS_BUCKET"),
		GCSPrefix:                 os.Getenv("ARKA_GCS_PREFIX"),
		GCSEndpoint:               os.Getenv("ARKA_GCS_ENDPOINT"),
		GCSAuthMode:               envOr("ARKA_GCS_AUTH_MODE", "adc"),
		GCSServiceAccountJSON:     os.Getenv("ARKA_GCS_SERVICE_ACCOUNT_JSON"),
		AzureAuthMode:             envOr("ARKA_AZURE_AUTH_MODE", "shared_key"),
		AzureAccountName:          os.Getenv("ARKA_AZURE_ACCOUNT_NAME"),
		AzureContainer:            os.Getenv("ARKA_AZURE_CONTAINER"),
		AzureEndpoint:             os.Getenv("ARKA_AZURE_ENDPOINT"),
		AzurePrefix:               os.Getenv("ARKA_AZURE_PREFIX"),
		AzureAccountKey:           os.Getenv("ARKA_AZURE_ACCOUNT_KEY"),
		AzureSASToken:             os.Getenv("ARKA_AZURE_SAS_TOKEN"),
		StoragePresignRedirect:    envOr("ARKA_STORAGE_PRESIGN_REDIRECT", "false") == "true",
		StoragePresignTTL:         presignTTL,
		StoragePresignMinBytes:    presignMinBytes,
		MetricsEnabled:            envOr("ARKA_METRICS_ENABLED", "true") == "true",
		MetricsListenAddr:         strings.TrimSpace(os.Getenv("ARKA_METRICS_LISTEN_ADDR")),
		MetricsAuthToken:          metricsToken,
		OTLPEndpoint:              strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")),
		OTELServiceName:           envOr("OTEL_SERVICE_NAME", "arka"),
		AuthSigningKey:            envOr("ARKA_AUTH_SIGNING_KEY", "arka-dev-signing-key-change-me-in-production"),
		TokenTTL:                  24 * time.Hour,
		BootstrapAdmin:            envOr("ARKA_BOOTSTRAP_ADMIN_USER", "admin"),
		BootstrapPass:             envOr("ARKA_BOOTSTRAP_ADMIN_PASSWORD", "arka-admin-dev"),
		ConsoleDistDir:            os.Getenv("ARKA_CONSOLE_DIST_DIR"),
		ShutdownTimeout:           15 * time.Second,
		MaxUploadBytes:            512 << 20, // 512 MiB default per-request cap
		ReplicaID:                 envOr("ARKA_REPLICA_ID", defaultReplicaID),
		ScannerURL:                strings.TrimSpace(os.Getenv("ARKA_SCANNER_URL")),
		ScannerToken:              os.Getenv("ARKA_SCANNER_TOKEN"),
		JobWorkerEnabled:          envOr("ARKA_JOB_WORKER_ENABLED", "true") == "true",
		JobConcurrency:            jobConcurrency,
		JobPollInterval:           jobPollInterval,
		JobLeaseTTL:               jobLeaseTTL,
		RetentionScheduleInterval: retentionSchedInterval,
		GCScheduleInterval:        gcSchedInterval,

		WebhookAllowPrivateNetworks: webhookNetworks == "true",
	}
	if cfg.StorageDriver != "fs" && cfg.StorageDriver != "s3" && cfg.StorageDriver != "azure_blob" && cfg.StorageDriver != "gcs" {
		return Config{}, fmt.Errorf("unsupported ARKA_STORAGE_DRIVER %q (must be fs, s3, azure_blob or gcs)", cfg.StorageDriver)
	}
	if cfg.StorageDriver == "s3" {
		if cfg.S3Endpoint == "" {
			return Config{}, fmt.Errorf("ARKA_S3_ENDPOINT is required")
		}
		switch cfg.S3AuthMode {
		case "static":
			if cfg.S3AccessKey == "" || cfg.S3SecretKey == "" {
				return Config{}, fmt.Errorf("static S3 auth requires ARKA_S3_ACCESS_KEY and ARKA_S3_SECRET_KEY")
			}
		case "aws_default":
			if cfg.S3AccessKey != "" || cfg.S3SecretKey != "" {
				return Config{}, fmt.Errorf("aws_default cannot be combined with static Arka S3 keys")
			}
		default:
			return Config{}, fmt.Errorf("unsupported ARKA_S3_AUTH_MODE")
		}
	}
	return cfg, nil
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envDurationOr(key string, fallback time.Duration) (time.Duration, error) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback, nil
	}
	return time.ParseDuration(v)
}

func envIntOr(key string, fallback int) (int, error) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback, nil
	}
	return strconv.Atoi(v)
}

func envInt64Or(key string, fallback int64) (int64, error) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback, nil
	}
	return strconv.ParseInt(v, 10, 64)
}

// CredentialKeys is shared by server startup and standalone migration commands.
// Production (the default) requires an independent persistent master key.
func CredentialKeys() (*credentialcrypto.Keyring, error) {
	key := os.Getenv("ARKA_CREDENTIAL_KEY")
	id := envOr("ARKA_CREDENTIAL_KEY_ID", "primary")
	if key == "" {
		if os.Getenv("ARKA_ENV") != "development" {
			return nil, fmt.Errorf("ARKA_CREDENTIAL_KEY is required (set ARKA_ENV=development only for a local installation)")
		}
		dir, err := os.UserConfigDir()
		if err != nil {
			return nil, err
		}
		key, err = credentialcrypto.DevelopmentKey(filepath.Join(dir, "arka"))
		if err != nil {
			return nil, fmt.Errorf("load local development credential key: %w", err)
		}
	}
	return credentialcrypto.New(id, key, os.Getenv("ARKA_CREDENTIAL_PREVIOUS_KEYS"))
}

func CredentialReencrypt() (bool, error) {
	val := os.Getenv("ARKA_CREDENTIAL_REENCRYPT")
	if val == "" {
		return false, nil
	}
	enabled, err := strconv.ParseBool(val)
	if err != nil {
		return false, fmt.Errorf("invalid ARKA_CREDENTIAL_REENCRYPT")
	}
	return enabled, nil
}
