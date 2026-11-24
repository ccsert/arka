package config

import (
	"fmt"
	"os"
	"strings"
	"time"
)

// Config holds all runtime settings for the Arka server.
type Config struct {
	ListenAddr       string
	BaseURL          string
	DatabaseURL      string
	StorageDriver    string // "fs" or "s3"
	StorageFSRoot    string
	S3Endpoint       string
	S3Region         string
	S3Bucket         string
	S3AccessKey        string
	S3SecretKey        string
	S3PathStyle        bool
	S3AutoCreateBucket bool
	AuthSigningKey     string
	TokenTTL         time.Duration
	BootstrapAdmin   string
	BootstrapPass    string
	ConsoleDistDir   string
	ShutdownTimeout  time.Duration
	MaxUploadBytes   int64
}

func Load() (Config, error) {
	cfg := Config{
		ListenAddr:      envOr("ARKA_LISTEN_ADDR", ":8080"),
		BaseURL:         strings.TrimRight(envOr("ARKA_BASE_URL", "http://localhost:8080"), "/"),
		DatabaseURL:     envOr("ARKA_DATABASE_URL", "postgres://arka:arka-dev-password@localhost:5439/arka?sslmode=disable"),
		StorageDriver:   strings.ToLower(envOr("ARKA_STORAGE_DRIVER", "fs")),
		StorageFSRoot:   envOr("ARKA_STORAGE_FS_ROOT", ".arka-data/blobs"),
		S3Endpoint:      os.Getenv("ARKA_S3_ENDPOINT"),
		S3Region:        envOr("ARKA_S3_REGION", "us-east-1"),
		S3Bucket:        envOr("ARKA_S3_BUCKET", "arka-blobs"),
		S3AccessKey:        os.Getenv("ARKA_S3_ACCESS_KEY"),
		S3SecretKey:        os.Getenv("ARKA_S3_SECRET_KEY"),
		S3PathStyle:        envOr("ARKA_S3_PATH_STYLE", "true") == "true",
		S3AutoCreateBucket: envOr("ARKA_S3_AUTO_CREATE_BUCKET", "true") == "true",
		AuthSigningKey:     envOr("ARKA_AUTH_SIGNING_KEY", "arka-dev-signing-key-change-me-in-production"),
		TokenTTL:        24 * time.Hour,
		BootstrapAdmin:  envOr("ARKA_BOOTSTRAP_ADMIN_USER", "admin"),
		BootstrapPass:   envOr("ARKA_BOOTSTRAP_ADMIN_PASSWORD", "arka-admin-dev"),
		ConsoleDistDir:  os.Getenv("ARKA_CONSOLE_DIST_DIR"),
		ShutdownTimeout: 15 * time.Second,
		MaxUploadBytes:  512 << 20, // 512 MiB default per-request cap
	}
	if cfg.StorageDriver != "fs" && cfg.StorageDriver != "s3" {
		return Config{}, fmt.Errorf("unsupported ARKA_STORAGE_DRIVER %q (must be fs or s3)", cfg.StorageDriver)
	}
	if cfg.StorageDriver == "s3" && (cfg.S3Endpoint == "" || cfg.S3AccessKey == "" || cfg.S3SecretKey == "") {
		return Config{}, fmt.Errorf("ARKA_S3_ENDPOINT, ARKA_S3_ACCESS_KEY, and ARKA_S3_SECRET_KEY are required when ARKA_STORAGE_DRIVER=s3")
	}
	return cfg, nil
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
