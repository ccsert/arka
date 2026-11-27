package perf

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/formats/raw"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/internal/store/postgres"
	"github.com/ccsert/arka/pkg/client"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type measurement struct {
	Latencies      []float64          `json:"latency_ms"`
	Ops            float64            `json:"ops_s"`
	AllocatedBytes float64            `json:"go_alloc_bytes_op"`
	Signature      string             `json:"signature"`
	PreparedCalls  map[string]float64 `json:"prepared_calls_per_op"`
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func setting(t *testing.T, key string) int {
	t.Helper()
	n, err := strconv.Atoi(os.Getenv(key))
	if err != nil || n < 1 {
		t.Fatalf("invalid %s", key)
	}
	return n
}

// Read session-local execution counts outside the timed interval. Simple protocol
// keeps this observer out of the prepared-statement cache it is measuring.
func preparedCounts(t *testing.T, pool *pgxpool.Pool) map[string]int64 {
	t.Helper()
	ctx := context.Background()
	totals := make(map[string]int64)
	for _, conn := range pool.AcquireAllIdle(ctx) {
		defer conn.Release()
		rows, err := conn.Query(ctx, "SELECT statement,generic_plans+custom_plans FROM pg_prepared_statements",
			pgx.QueryExecModeSimpleProtocol)
		check(t, err)
		for rows.Next() {
			var sql string
			var n int64
			check(t, rows.Scan(&sql, &n))
			totals[sql] += n
		}
		rows.Close()
		check(t, rows.Err())
	}
	return totals
}

func sample(t *testing.T, pool *pgxpool.Pool, op func() string, warm, duration time.Duration) measurement {
	t.Helper()
	expected := op()
	for end := time.Now().Add(warm); time.Now().Before(end); {
		if op() != expected {
			t.Fatal("result changed during warm-up")
		}
	}
	var before, after runtime.MemStats
	previous := preparedCounts(t, pool)
	runtime.ReadMemStats(&before)
	result := measurement{Signature: expected}
	start := time.Now()
	for time.Since(start) < duration {
		tick := time.Now()
		actual := op()
		result.Latencies = append(result.Latencies, float64(time.Since(tick))/float64(time.Millisecond))
		if actual != expected {
			t.Fatal("result changed during sampling")
		}
	}
	elapsed := time.Since(start)
	runtime.ReadMemStats(&after)
	result.Ops = float64(len(result.Latencies)) / elapsed.Seconds()
	result.AllocatedBytes = float64(after.TotalAlloc-before.TotalAlloc) / float64(len(result.Latencies))
	result.PreparedCalls = make(map[string]float64)
	for sql, executions := range preparedCounts(t, pool) {
		if delta := executions - previous[sql]; delta > 0 {
			result.PreparedCalls[sql] = float64(delta) / float64(len(result.Latencies))
		}
	}
	return result
}

func TestMetadataWorkloads(t *testing.T) {
	out := os.Getenv("ARKA_PERF_GO_OUT")
	if out == "" {
		t.Skip("run via scripts/perf/run_ab_bench.sh")
	}
	ctx := context.Background()
	dsn := os.Getenv("ARKA_DATABASE_URL")
	target, err := url.Parse(dsn)
	check(t, err)
	if target.Host != "127.0.0.1:5439" || target.Path != "/arka_perf_bench" ||
		target.Query().Encode() != "pool_max_conns=8&sslmode=disable" {
		t.Fatal("requires the local arka_perf_bench DSN")
	}
	store, err := postgres.Open(ctx, dsn)
	check(t, err)
	defer store.Close()
	var db string
	check(t, store.Pool().QueryRow(ctx, "SELECT current_database()").Scan(&db))
	if db != "arka_perf_bench" {
		t.Fatal("wrong fixture database")
	}
	admin, err := store.GetUserByUsername(ctx, "perf-admin")
	check(t, err)
	authService := auth.NewService(store, "isolated-benchmark-session-key", 24*time.Hour)
	token, _, err := authService.IssueSessionToken(admin)
	check(t, err)
	formats := spi.NewFormatRegistry()
	formats.MustRegister(raw.New())
	kernel := core.NewKernel(core.KernelOptions{Store: store, Auth: authService, Formats: formats, BaseURL: "http://perf.invalid"})
	defer kernel.Shutdown(ctx)
	server := httptest.NewServer(httpapi.NewServer(httpapi.ServerOptions{Kernel: kernel}).Handler())
	defer server.Close()
	api := client.New(server.URL, token)
	hot, err := store.GetRepositoryByName(ctx, "perf-r0000")
	check(t, err)
	var used int64
	check(t, store.Pool().QueryRow(ctx, "SELECT used_bytes FROM perf_fixture.usage_reference WHERE repo_id=$1", hot.ID).Scan(&used))
	results := map[string]measurement{}
	warm := time.Duration(setting(t, "ARKA_PERF_WARMUP")) * time.Second
	duration := time.Duration(setting(t, "ARKA_PERF_SECONDS")) * time.Second
	measure := func(name string, op func() string) {
		t.Log(name)
		results[name] = sample(t, store.Pool(), op, warm, duration)
	}
	repos := setting(t, "ARKA_PERF_REPOS")
	measure("http_repositories", func() string {
		page, err := api.ListRepositories(ctx, nil)
		check(t, err)
		if page.Total != repos || len(page.Items) != repos {
			t.Fatalf("repository page total=%d len=%d", page.Total, len(page.Items))
		}
		hash := sha256.New()
		var assets int64
		for _, r := range page.Items {
			assets += r.AssetCount
			fmt.Fprintf(hash, "%s:%d:%d\n", r.ID, r.AssetCount, r.TotalBytes)
		}
		if assets != 1000000 {
			t.Fatalf("repository stats contain %d assets", assets)
		}
		return fmt.Sprintf("%x", hash.Sum(nil))
	})
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte("0")))
	rare, common, cold := "rare-key", "packages", "perf-r0001"
	for _, c := range []struct {
		name   string
		params client.SearchAssetsParams
		total  int64
	}{
		{"empty", client.SearchAssetsParams{}, 1000000},
		{"rare", client.SearchAssetsParams{Q: &rare}, 100},
		{"common", client.SearchAssetsParams{Q: &common}, 999900},
		{"sha256", client.SearchAssetsParams{Sha256: &digest}, 10},
		{"one_repo", client.SearchAssetsParams{Repo: &cold}, 751},
	} {
		measure("http_search_"+c.name, func() string {
			page, err := api.SearchAssets(ctx, &c.params)
			check(t, err)
			if page.Total != c.total || int64(len(page.Items)) != min(50, c.total) {
				t.Fatalf("search %s page total=%d len=%d", c.name, page.Total, len(page.Items))
			}
			hash := sha256.New()
			for _, item := range page.Items {
				fmt.Fprintln(hash, item.AssetID)
			}
			return fmt.Sprintf("%d:%x", page.Total, hash.Sum(nil))
		})
	}
	measure("store_hot_stats", func() string {
		n, b, err := store.RepositoryStats(ctx, hot.ID)
		check(t, err)
		if n != 250000 || b != used {
			t.Fatalf("hot stats: %d %d", n, b)
		}
		return fmt.Sprintf("%d:%d", n, b)
	})
	// An absent blob keeps the probe from inserting even on a broken quota implementation.
	probe := domain.Asset{ID: domain.NewAssetID(), RepoID: hot.ID, BlobID: domain.NewBlobID(),
		Path: "perf-probe/over-quota", SizeBytes: 1 << 40}
	if hot.QuotaBytes != 20000000000 {
		t.Fatal("hot repository quota mismatch")
	}
	measure("store_quota_rejected", func() string {
		_, projected, err := store.UpsertAssetWithQuota(ctx, probe, hot.QuotaBytes)
		if !domain.IsCode(err, domain.ErrCodeQuotaExceeded) || projected != used+probe.SizeBytes {
			t.Fatalf("unexpected quota decision %d: %v", projected, err)
		}
		return strconv.FormatInt(projected, 10)
	})
	payload, err := json.Marshal(results)
	check(t, err)
	check(t, os.WriteFile(out, payload, 0600))
}
