package scanner

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Addr, Token, WorkDir, DBDir, DBArchive, DBArchiveSHA256 string
	Syft, Grype                                             string
	DBAutoUpdate, DBValidateAge                             bool
	MaxConcurrent, MaxQueue                                 int
	MaxArtifact, MaxWorkspace, DiskQuota, MinFree           int64
	Timeout, DBPoll, DBMaxAge                               time.Duration
}

func LoadConfig() (Config, error) {
	conf := Config{
		Addr:            envOr("ARKA_SCANNER_LISTEN_ADDR", ":8091"),
		Token:           os.Getenv("ARKA_SCANNER_TOKEN"),
		WorkDir:         envOr("ARKA_SCANNER_WORK_DIR", filepath.Join(os.TempDir(), "arka-scanner")),
		DBDir:           os.Getenv("ARKA_SCANNER_GRYPE_DB_DIR"),
		DBArchive:       os.Getenv("ARKA_SCANNER_GRYPE_DB_ARCHIVE"),
		DBArchiveSHA256: os.Getenv("ARKA_SCANNER_GRYPE_DB_ARCHIVE_SHA256"),
		Syft:            envOr("ARKA_SCANNER_SYFT_BIN", "syft"),
		Grype:           envOr("ARKA_SCANNER_GRYPE_BIN", "grype"),
	}
	if len(strings.TrimSpace(conf.Token)) < 16 || strings.ContainsAny(conf.Token, " \t\r\n") {
		return conf, fmt.Errorf("ARKA_SCANNER_TOKEN must contain at least 16 non-whitespace characters")
	}
	if conf.DBDir == "" {
		cache, err := os.UserCacheDir()
		if err != nil {
			return conf, fmt.Errorf("resolve Grype cache: %w", err)
		}
		conf.DBDir = filepath.Join(cache, "grype", "db")
	}
	var err error
	conf.DBAutoUpdate, err = strconv.ParseBool(envOr("GRYPE_DB_AUTO_UPDATE", "false"))
	if err != nil {
		return conf, fmt.Errorf("invalid GRYPE_DB_AUTO_UPDATE: %w", err)
	}
	conf.DBValidateAge, err = strconv.ParseBool(envOr("GRYPE_DB_VALIDATE_AGE", "true"))
	if err != nil {
		return conf, fmt.Errorf("invalid GRYPE_DB_VALIDATE_AGE: %w", err)
	}
	conf.DBMaxAge, err = time.ParseDuration(envOr("GRYPE_DB_MAX_ALLOWED_BUILT_AGE", "120h"))
	if err != nil {
		return conf, fmt.Errorf("invalid GRYPE_DB_MAX_ALLOWED_BUILT_AGE: %w", err)
	}
	if conf.DBArchive != "" && (conf.DBDir == "" || !validDigest(conf.DBArchiveSHA256)) {
		return conf, fmt.Errorf("database archive requires ARKA_SCANNER_GRYPE_DB_DIR and a lowercase SHA-256")
	}
	limits := []struct {
		name string
		out  *int64
		def  int64
		min  int64
		max  int64
	}{
		{"MAX_ARTIFACT_BYTES", &conf.MaxArtifact, 128 << 20, 1, 1 << 40},
		{"MAX_WORKSPACE_BYTES", &conf.MaxWorkspace, 512 << 20, 1, 1 << 41},
		{"DISK_QUOTA_BYTES", &conf.DiskQuota, 2 << 30, 1, 1 << 50},
		{"MIN_FREE_BYTES", &conf.MinFree, 32 << 20, 0, 1 << 50},
	}
	for _, limit := range limits {
		n, err := envInt("ARKA_SCANNER_"+limit.name, limit.def, limit.min, limit.max)
		if err != nil {
			return conf, err
		}
		*limit.out = n
	}
	if conf.MaxArtifact >= conf.MaxWorkspace || conf.MaxWorkspace > conf.DiskQuota {
		return conf, fmt.Errorf("scanner limits must satisfy artifact < workspace <= disk quota")
	}
	workers, err := envInt("ARKA_SCANNER_MAX_CONCURRENT", 2, 1, 128)
	if err != nil {
		return conf, err
	}
	queue, err := envInt("ARKA_SCANNER_MAX_QUEUE", 8, 0, 8192)
	if err != nil {
		return conf, err
	}
	conf.MaxConcurrent, conf.MaxQueue = int(workers), int(queue)
	conf.Timeout, err = time.ParseDuration(envOr("ARKA_SCANNER_TIMEOUT", "4m"))
	if err != nil || conf.Timeout < time.Second {
		return conf, fmt.Errorf("ARKA_SCANNER_TIMEOUT must be a duration of at least 1s")
	}
	conf.DBPoll, err = time.ParseDuration(envOr("ARKA_SCANNER_DB_POLL_INTERVAL", "1m"))
	if err != nil || conf.DBPoll < time.Second {
		return conf, fmt.Errorf("ARKA_SCANNER_DB_POLL_INTERVAL must be a duration of at least 1s")
	}
	conf.WorkDir, err = filepath.Abs(conf.WorkDir)
	return conf, err
}

func envOr(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func envInt(name string, fallback, minValue, maxValue int64) (int64, error) {
	v, err := strconv.ParseInt(envOr(name, strconv.FormatInt(fallback, 10)), 10, 64)
	if err != nil || v < minValue || v > maxValue {
		return 0, fmt.Errorf("%s must be between %d and %d", name, minValue, maxValue)
	}
	return v, nil
}
