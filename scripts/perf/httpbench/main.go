// Command httpbench measures selected workloads against a disposable Arka deployment.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	databaseEnv     = "ARKA_PERF_DATABASE_URL"
	maxRequests     = 1_000_000
	maxWorkers      = 1024
	maxLargeWorkers = 128
	maxSmallBytes   = 1 << 20
	maxLargeMiB     = 16 << 10
	maxTimeout      = time.Hour
)

type config struct {
	Scenario        string        `json:"scenario"`
	Target          string        `json:"target"`
	Repo            string        `json:"repository,omitempty"`
	IndexPath       string        `json:"index_path,omitempty"`
	Requests        int           `json:"requests_per_phase"`
	Workers         int           `json:"workers"`
	LargeWorkers    int           `json:"large_workers,omitempty"`
	SmallBytes      int64         `json:"small_bytes,omitempty"`
	LargeBytes      int64         `json:"large_bytes,omitempty"`
	Timeout         time.Duration `json:"-"`
	Storage         string        `json:"-"`
	PostgresVersion string        `json:"-"`
	ServerCommit    string        `json:"-"`
}

var repoName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)
var commitSHA = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

func parseConfig(args []string) (config, error) {
	var cfg config
	flags := flag.NewFlagSet("httpbench", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	flags.StringVar(&cfg.Scenario, "scenario", "", "mixed-upload or hot-index")
	flags.StringVar(&cfg.Target, "url", "", "base URL of the disposable registry")
	flags.StringVar(&cfg.Repo, "repo", "", "disposable hosted Raw repository for mixed-upload")
	flags.StringVar(&cfg.IndexPath, "index-path", "", "index path on the target for hot-index")
	flags.IntVar(&cfg.Requests, "requests", 200, "small uploads or GET requests per measured phase")
	flags.IntVar(&cfg.Workers, "workers", 4, "concurrent small uploads or index reads")
	flags.IntVar(&cfg.LargeWorkers, "large-workers", 2, "concurrent large uploads for mixed-upload")
	flags.Int64Var(&cfg.SmallBytes, "small-bytes", 1024, "small object size in bytes for mixed-upload")
	largeMiB := flags.Int64("large-mib", 32, "large object size in MiB for mixed-upload")
	flags.DurationVar(&cfg.Timeout, "timeout", 2*time.Minute, "per-request timeout")
	flags.StringVar(&cfg.Storage, "storage", "", "storage driver and implementation/version if known (e.g. s3/RustFS-1.0.4)")
	flags.StringVar(&cfg.PostgresVersion, "postgres-version", "", "server version when "+databaseEnv+" is unavailable")
	flags.StringVar(&cfg.ServerCommit, "server-commit", "", "Git commit of the deployed server, from its build record")
	if err := flags.Parse(args); err != nil {
		return cfg, err
	}
	if flags.NArg() != 0 {
		return cfg, errors.New("unexpected positional arguments")
	}
	if err := checkLimits(
		limit{"requests", int64(cfg.Requests), maxRequests},
		limit{"workers", int64(cfg.Workers), maxWorkers},
	); err != nil {
		return cfg, err
	}
	if cfg.Timeout <= 0 || cfg.Timeout > maxTimeout {
		return cfg, fmt.Errorf("--timeout must be greater than zero and at most %s", maxTimeout)
	}
	target, err := url.Parse(cfg.Target)
	if err != nil || target == nil || (target.Scheme != "http" && target.Scheme != "https") ||
		target.Hostname() == "" || target.User != nil || target.RawQuery != "" || target.ForceQuery || target.Fragment != "" {
		return cfg, errors.New("--url requires an HTTP(S) base URL without credentials, query or fragment")
	}
	cfg.Target = strings.TrimRight(cfg.Target, "/")
	if strings.TrimSpace(cfg.Storage) == "" {
		return cfg, errors.New("--storage is required to identify the benchmark repository's storage backend")
	}
	if cfg.ServerCommit != "" && !commitSHA.MatchString(cfg.ServerCommit) {
		return cfg, errors.New("--server-commit requires a full lowercase Git SHA")
	}
	switch cfg.Scenario {
	case "mixed-upload":
		if !repoName.MatchString(cfg.Repo) || cfg.IndexPath != "" {
			return cfg, errors.New("mixed-upload requires --repo with a single repository name")
		}
		if err := checkLimits(
			limit{"large-workers", int64(cfg.LargeWorkers), maxLargeWorkers},
			limit{"small-bytes", cfg.SmallBytes, maxSmallBytes},
			limit{"large-mib", *largeMiB, maxLargeMiB},
		); err != nil {
			return cfg, err
		}
		cfg.LargeBytes = *largeMiB << 20
		if cfg.LargeBytes <= cfg.SmallBytes {
			return cfg, errors.New("the large object must be larger than the small object")
		}
	case "hot-index":
		if cfg.Repo != "" || !validIndexPath(cfg.IndexPath) {
			return cfg, errors.New("hot-index requires --index-path, an absolute path on the target without a query or fragment")
		}
		var invalid string
		flags.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "large-mib", "large-workers", "small-bytes":
				invalid = f.Name
			}
		})
		if invalid != "" {
			return cfg, fmt.Errorf("--%s only applies to mixed-upload", invalid)
		}
		cfg.LargeWorkers, cfg.SmallBytes = 0, 0
	default:
		return cfg, errors.New("--scenario must be mixed-upload or hot-index")
	}
	return cfg, nil
}

type limit struct {
	flag       string
	value, max int64
}

func checkLimits(limits ...limit) error {
	for _, l := range limits {
		if l.value < 1 || l.value > l.max {
			return fmt.Errorf("--%s must be between 1 and %d", l.flag, l.max)
		}
	}
	return nil
}

func validIndexPath(path string) bool {
	u, err := url.Parse(path)
	if err != nil || !strings.HasPrefix(path, "/") || strings.ContainsAny(path, "%?#\\") ||
		u.Path != path || strings.Contains(path, "//") {
		return false
	}
	for _, segment := range strings.Split(path, "/") {
		if segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

type runnerProvenance struct {
	GitCommit string `json:"git_commit"`
	Dirty     bool   `json:"dirty"`
	GoVersion string `json:"go_version"`
	OS        string `json:"os"`
	Arch      string `json:"arch"`
}

type serverProvenance struct {
	Commit          string `json:"server_commit"`
	Version         string `json:"server_version"`
	PostgresVersion string `json:"postgres_version"`
	PostgresSource  string `json:"postgres_version_source"`
	StorageBackend  string `json:"storage_backend"`
}

type report struct {
	Runner         runnerProvenance `json:"runner"`
	Server         serverProvenance `json:"server"`
	Parameters     config           `json:"parameters"`
	RequestTimeout string           `json:"request_timeout"`
	StartedAt      time.Time        `json:"started_at"`
	ETag           string           `json:"index_etag,omitempty"`
	ObjectPrefix   string           `json:"object_prefix,omitempty"`
	OverlapMethod  string           `json:"overlap_method,omitempty"`
	Results        []result         `json:"results"`
}

func newHTTPClient(timeout time.Duration) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	// Keep most of the request deadline available for transferring the body.
	transport.ExpectContinueTimeout = min(time.Second, timeout/4)
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		// A redirect can measure the wrong backend and forward a publish request.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func run(ctx context.Context, cfg config, token, dsn string, output io.Writer) error {
	client := newHTTPClient(cfg.Timeout)
	defer client.CloseIdleConnections()
	target := requester{client: client, token: token, base: cfg.Target}
	runner, err := captureRunner(ctx)
	if err != nil {
		return err
	}
	server, err := captureServer(ctx, target, cfg, dsn)
	if err != nil {
		return err
	}
	out := report{Runner: runner, Server: server, Parameters: cfg, RequestTimeout: cfg.Timeout.String(), StartedAt: time.Now().UTC()}
	switch cfg.Scenario {
	case "mixed-upload":
		out.OverlapMethod = overlapMethod
		out.Results, out.ObjectPrefix, err = mixedUpload(ctx, target, cfg)
	case "hot-index":
		out.Results, out.ETag, err = hotIndex(ctx, target, cfg)
	}
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(output)
	encoder.SetIndent("", "  ")
	return encoder.Encode(out)
}

func captureRunner(ctx context.Context) (runnerProvenance, error) {
	meta := runnerProvenance{GoVersion: runtime.Version(), OS: runtime.GOOS, Arch: runtime.GOARCH}
	sha, err := exec.CommandContext(ctx, "git", "rev-parse", "HEAD").Output()
	if err != nil {
		return meta, fmt.Errorf("read benchmark Git commit: %w", err)
	}
	meta.GitCommit = strings.TrimSpace(string(sha))
	status, err := exec.CommandContext(ctx, "git", "status", "--porcelain", "--untracked-files=normal").Output()
	if err != nil {
		return meta, fmt.Errorf("read benchmark Git status: %w", err)
	}
	meta.Dirty = len(status) != 0
	return meta, nil
}

func captureServer(ctx context.Context, target requester, cfg config, dsn string) (serverProvenance, error) {
	meta := serverProvenance{StorageBackend: cfg.Storage, Commit: cfg.ServerCommit, Version: "unknown"}
	if meta.Commit == "" {
		meta.Commit = "unknown"
	}
	var err error
	meta.PostgresVersion, meta.PostgresSource, err = postgresVersion(ctx, cfg, dsn)
	if err != nil {
		return meta, err
	}
	var health struct {
		Version string `json:"version"`
	}
	_, err = target.request(ctx, http.MethodGet, "/api/v1/health", "", 0, nil, http.StatusOK, func(r io.Reader) error {
		return json.NewDecoder(io.LimitReader(r, 64<<10)).Decode(&health)
	})
	if err != nil {
		return meta, fmt.Errorf("read target build version: %w", err)
	}
	if version := strings.TrimSpace(health.Version); version != "" {
		meta.Version = version
	}
	return meta, nil
}

func postgresVersion(ctx context.Context, cfg config, dsn string) (string, string, error) {
	if dsn == "" {
		if version := strings.TrimSpace(cfg.PostgresVersion); version != "" {
			return version, "supplied", nil
		}
		return "", "", errors.New("set " + databaseEnv + " or supply --postgres-version")
	}
	ctx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()
	db, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return "", "", errors.New("cannot connect to the PostgreSQL target in " + databaseEnv)
	}
	defer db.Close(ctx)
	var version string
	if err := db.QueryRow(ctx, "SHOW server_version").Scan(&version); err != nil {
		return "", "", errors.New("cannot read PostgreSQL server_version")
	}
	return version, "query", nil
}

func main() {
	cfg, err := parseConfig(os.Args[1:])
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err == nil {
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		err = run(ctx, cfg, os.Getenv("ARKA_TOKEN"), os.Getenv(databaseEnv), os.Stdout)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "httpbench:", err)
		os.Exit(1)
	}
}
