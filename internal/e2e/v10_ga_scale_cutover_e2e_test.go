package e2e

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/events"
	"github.com/ccsert/arka/internal/formats/maven"
	"github.com/ccsert/arka/internal/formats/raw"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/migration/artifactory"
	"github.com/ccsert/arka/internal/migration/harbor"
	"github.com/ccsert/arka/internal/migration/nexus3"
	"github.com/ccsert/arka/internal/spi"
	s3store "github.com/ccsert/arka/internal/storage/s3"
	"github.com/ccsert/arka/internal/store/postgres"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
	"github.com/google/uuid"
)

type v10Fixture struct {
	ctx       context.Context
	store     *postgres.Store
	kernel    *core.Kernel
	auth      *auth.Service
	pool      domain.StoragePool
	blob      spi.BlobStore
	namespace string
}

func newV10Fixture(t testing.TB, bucket string, drivers ...spi.FormatDriver) v10Fixture {
	t.Helper()
	dsn := os.Getenv("ARKA_E2E_DATABASE_URL")
	if dsn == "" || os.Getenv("ARKA_TEST_S3_ENDPOINT") == "" {
		t.Skip("requires ARKA_E2E_DATABASE_URL and ARKA_TEST_S3_ENDPOINT")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	root, err := postgres.Open(ctx, dsn)
	mustV10(t, err)
	t.Cleanup(root.Close)
	namespace := "v10_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	_, err = root.Pool().Exec(ctx, "CREATE SCHEMA "+namespace)
	mustV10(t, err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_, err := root.Pool().Exec(ctx, "DROP SCHEMA "+namespace+" CASCADE")
		mustV10(t, err)
	})
	isolated, err := url.Parse(dsn)
	mustV10(t, err)
	query := isolated.Query()
	query.Set("search_path", namespace)
	query.Set("pool_max_conns", "16")
	isolated.RawQuery = query.Encode()
	store, err := postgres.Open(ctx, isolated.String())
	mustV10(t, err)
	t.Cleanup(store.Close)
	mustV10(t, store.Migrate(ctx))
	f := newV10Kernel(t, ctx, store, v10S3Config(bucket), drivers...)
	f.namespace = namespace
	return f
}

func v10S3Config(bucket string) s3store.Config {
	access, secret := os.Getenv("ARKA_TEST_S3_ACCESS_KEY"), os.Getenv("ARKA_TEST_S3_SECRET_KEY")
	if access == "" {
		access = "arka-rustfs"
	}
	if secret == "" {
		secret = "arka-rustfs-dev-password"
	}
	return s3store.Config{
		Endpoint: os.Getenv("ARKA_TEST_S3_ENDPOINT"), Region: "us-east-1", Bucket: bucket,
		PathStyle: true, AccessKey: access, SecretKey: secret,
	}
}

func newV10Kernel(t testing.TB, ctx context.Context, store *postgres.Store, config s3store.Config, drivers ...spi.FormatDriver) v10Fixture {
	t.Helper()
	return newV10KernelWithCopy(t, ctx, store, store, config, nil, drivers...)
}

func newV10KernelWithCopy(t testing.TB, ctx context.Context, store *postgres.Store, runtimeStore spi.Store, config s3store.Config, copyInventory *core.MigrationCopyInventory, drivers ...spi.FormatDriver) v10Fixture {
	t.Helper()
	cfg, err := json.Marshal(config)
	mustV10(t, err)
	pool, err := store.EnsureDefaultPool(ctx, domain.StoragePool{Name: "default", Driver: "s3", Config: cfg})
	mustV10(t, err)
	blobs := spi.NewBlobStoreRegistry()
	blobs.MustRegister("s3", s3store.Factory)
	blob, err := blobs.Build(ctx, pool.Driver, pool.Config)
	mustV10(t, err)
	formats := spi.NewFormatRegistry()
	if len(drivers) == 0 {
		drivers = []spi.FormatDriver{raw.New(), maven.New()}
	}
	for _, driver := range drivers {
		formats.MustRegister(driver)
	}
	migrations := spi.NewMigrationSourceRegistry()
	migrations.MustRegister(nexus3.New())
	migrations.MustRegister(artifactory.New())
	migrations.MustRegister(harbor.New())
	authn := auth.NewService(store, "v10-e2e-auth-key", time.Hour)
	kernel := core.NewKernel(core.KernelOptions{
		Store: runtimeStore, Formats: formats, BlobStores: blobs, MigrationDrivers: migrations, MigrationCopyInventory: copyInventory,
		Auth: authn, Events: events.NewBus(), DefaultPoolID: pool.ID, DefaultBlobStore: blob,
	})
	kernel.ConfigureStoredEgress(store)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		mustV10(t, kernel.Shutdown(ctx))
	})
	return v10Fixture{ctx: ctx, store: store, kernel: kernel, auth: authn, pool: pool, blob: blob}
}

func (f v10Fixture) server(t testing.TB) *client.Client {
	t.Helper()
	server := httptest.NewServer(httpapi.NewServer(httpapi.ServerOptions{Kernel: f.kernel}).Handler())
	t.Cleanup(server.Close)
	user, err := f.store.CreateUser(f.ctx, domain.User{ID: domain.NewUserID(), Username: "admin", Role: domain.RoleAdmin})
	mustV10(t, err)
	token, _, err := f.auth.IssueSessionToken(user)
	mustV10(t, err)
	return client.New(server.URL, token)
}

func (f v10Fixture) cleanupBlobs(t testing.TB, payloads ...[]byte) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		for _, payload := range payloads {
			mustV10(t, f.deleteBlob(ctx, sha256Hex(payload)))
		}
	})
}

func (f v10Fixture) deleteBlob(ctx context.Context, digest string) error {
	key, err := f.store.LookupBlobObjectKey(ctx, f.pool.ID, digest)
	if domain.IsCode(err, domain.ErrCodeNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return f.blob.Delete(ctx, key)
}

func mustV10(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestLivePostgresV10CutoverParity(t *testing.T) {
	f := newV10Fixture(t, "arka-v10-test")
	cli := f.server(t)
	first, second := []byte("SHA-256 fixture "+f.namespace), []byte("SHA-1 fixture "+f.namespace)
	extra := []byte("extra fixture " + f.namespace)
	f.cleanupBlobs(t, first, second, extra)

	var scenario atomic.Int32
	nexus := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		state := scenario.Load()
		switch r.URL.Path {
		case "/service/rest/v1/repositories":
			_ = json.NewEncoder(w).Encode([]map[string]string{{"name": "source-raw", "format": "raw", "type": "hosted"}})
		case "/service/rest/v1/assets":
			asset := func(name string, body []byte, checksums map[string]string) map[string]any {
				return map[string]any{
					"path": "/" + name, "downloadUrl": "http://" + r.Host + "/asset/" + name,
					"fileSize": len(body), "checksum": checksums,
				}
			}
			token := "second"
			items := []map[string]any{asset("z.bin", second, map[string]string{"sha1": strings.ToUpper(sha1Hex(second))})}
			if r.URL.Query().Get("continuationToken") == token {
				token = ""
				digest := sha256Hex(first)
				if state == 2 {
					digest = sha256Hex([]byte("changed checksum"))
				}
				items = []map[string]any{asset("a.bin", first, map[string]string{"sha256": digest, "sha1": sha1Hex(first)})}
				if state == 1 {
					items = append(items, asset("missing.bin", first, nil))
				}
				if state == 4 {
					token = "second"
					items = []map[string]any{}
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"items": items, "continuationToken": token})
		case "/asset/a.bin":
			if state == 2 || state == 3 {
				_, _ = w.Write([]byte(strings.Repeat("X", len(first))))
				return
			}
			_, _ = w.Write(first)
		case "/asset/z.bin":
			_, _ = w.Write(second)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(nexus.Close)

	source, err := cli.CreateMigrationSource(f.ctx, api.CreateMigrationSourceRequest{
		Name: "nexus-cutover", Driver: "nexus3", BaseURL: nexus.URL,
	})
	mustV10(t, err)
	provisioned, err := cli.ProvisionFromMigrationSource(f.ctx, source.ID, api.ProvisionFromSourceRequest{
		Mode: "hosted", RepoNames: []string{"source-raw"}, NamePrefix: "arka-",
	})
	mustV10(t, err)
	if provisioned.Created != 1 || len(provisioned.Items) != 1 {
		t.Fatalf("provision target: %+v", provisioned)
	}
	target := provisioned.Items[0]
	input := api.VerifyMigrationRequest{SourceRepoName: "source-raw", TargetRepoID: target.RepoID, ShadowReadSample: 5}
	job, err := cli.StartMigrationJob(f.ctx, api.StartMigrationJobRequest{
		SourceID: source.ID, SourceRepoName: input.SourceRepoName, TargetRepoID: target.RepoID,
	})
	mustV10(t, err)
	if job := waitForMigrationJob(t, f.ctx, cli, job.ID); job.Status != "completed" || job.ImportedCount != 2 {
		t.Fatalf("import: %+v", job)
	}
	verify := func() api.VerifyMigrationResponse {
		report, err := cli.VerifyMigrationParity(f.ctx, source.ID, input)
		mustV10(t, err)
		return report
	}
	binary := filepath.Join(t.TempDir(), "arkactl")
	build := exec.CommandContext(f.ctx, "go", "build", "-o", binary, "./cmd/arkactl")
	build.Dir = "../.."
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build arkactl: %v\n%s", err, output)
	}
	assertCLI := func(ready bool) {
		cmd := exec.CommandContext(f.ctx, binary, "migrate", "verify", "--source", source.ID,
			"--source-repo", input.SourceRepoName, "--target-repo", target.RepoID, "--shadow-read", "5", "--json")
		cmd.Env = append(os.Environ(), "ARKA_URL="+cli.BaseURL, "ARKA_TOKEN="+cli.Token)
		stdout, err := cmd.Output()
		var exitErr *exec.ExitError
		if ready && err != nil || !ready && (!errors.As(err, &exitErr) || exitErr.ExitCode() != 1) {
			t.Fatalf("CLI ready=%t: %v, stdout=%s", ready, err, stdout)
		}
		var report api.VerifyMigrationResponse
		mustV10(t, json.Unmarshal(stdout, &report))
		if report.ReadyForCutover != ready {
			t.Fatalf("CLI report ready=%t: %+v", ready, report)
		}
	}

	if r := verify(); !r.ReadyForCutover || r.Matched != 2 || r.TotalRemote != 2 || r.TotalLocal != 2 ||
		r.ShadowReadChecked != 2 || r.ShadowReadPassed != 2 {
		t.Fatalf("expected full parity: %+v", r)
	}
	assertCLI(true)
	scenario.Store(1)
	if r := verify(); r.ReadyForCutover || r.MissingCount != 1 || !slices.Equal(r.MissingSample, []string{"missing.bin"}) {
		t.Fatalf("expected missing asset: %+v", r)
	}
	assertCLI(false)
	scenario.Store(2)
	if r := verify(); r.ReadyForCutover || r.ChecksumMismatchCount != 1 ||
		len(r.ChecksumMismatches) != 1 || r.ChecksumMismatches[0].Algorithm != "sha256" {
		t.Fatalf("expected SHA-256 mismatch: %+v", r)
	}
	scenario.Store(3)
	input.ShadowReadSample = 1
	if r := verify(); r.ReadyForCutover || r.ChecksumMismatchCount != 0 || r.ShadowReadFailed != 1 ||
		len(r.ShadowReadFailures) != 1 || r.ShadowReadFailures[0].Path != "a.bin" {
		t.Fatalf("expected sorted sample to catch stale checksum and equal-length changed bytes: %+v", r)
	}
	scenario.Store(4)
	if r := verify(); r.ReadyForCutover || len(r.Blockers) != 1 ||
		r.Blockers[0].Code != "source_inventory_incomplete" || !strings.Contains(r.Blockers[0].Detail, "repeated a continuation token") {
		t.Fatalf("expected structured pagination blocker: %+v", r)
	}
	scenario.Store(0)
	mustV10(t, cli.UploadAsset(f.ctx, target.TargetRepoName, "extra.bin", bytes.NewReader(extra), ""))
	if r := verify(); !r.ReadyForCutover || r.ExtraInArkaCount != 1 {
		t.Fatalf("expected extra asset allowed by default: %+v", r)
	}
	strict := false
	input.AllowExtraInArka = &strict
	if r := verify(); r.ReadyForCutover || r.ExtraInArkaCount != 1 {
		t.Fatalf("expected strict extra failure: %+v", r)
	}
	input.SourceRepoName = "does-not-exist"
	if _, err := cli.VerifyMigrationParity(f.ctx, source.ID, input); err == nil || !strings.Contains(err.Error(), "source repository not found") {
		t.Fatalf("expected unknown source repository error: %v", err)
	}
	var audits int
	err = f.store.Pool().QueryRow(f.ctx, `SELECT COUNT(*) FROM audit_events WHERE action = 'migration.verify'
		AND outcome = 'not_ready' AND request_id <> '' AND detail->>'targetRepoId' = $1`, target.RepoID).Scan(&audits)
	mustV10(t, err)
	if audits != 6 {
		t.Fatalf("expected six not_ready audit events, got %d", audits)
	}
}

const (
	v10RepositoryCount = 1000
	v10ProtocolWorkers = 16
	v10ProtocolPairs   = 128
	v10ProtocolPath    = "allowed/fixture.bin"
)

type v10ScaleFixture struct {
	v10Fixture
	repo    domain.Repository
	member  domain.Principal
	hosted  []string
	payload []byte
}

func newV10ScaleFixture(t testing.TB) v10ScaleFixture {
	t.Helper()
	f := newV10Fixture(t, "arka-v10-test")
	tag, err := f.store.Pool().Exec(f.ctx, `
		INSERT INTO repositories (id, name, format, repo_type, pool_id, upstream_config)
		SELECT gen_random_uuid(), 'repo-' || lpad(n::text, 4, '0'),
			(ARRAY['raw','maven'])[(n % 2) + 1],
			(ARRAY['hosted','proxy','group'])[(n % 3) + 1], $1,
			CASE WHEN n % 3 = 1 THEN '{"url":"https://upstream.invalid"}'::jsonb END
		FROM generate_series(0, $2::int - 1) AS n`, f.pool.ID, v10RepositoryCount)
	mustV10(t, err)
	if tag.RowsAffected() != v10RepositoryCount {
		t.Fatalf("seeded %d repositories", tag.RowsAffected())
	}
	repo, err := f.store.GetRepositoryByName(f.ctx, "repo-0000")
	mustV10(t, err)
	user, err := f.store.CreateUser(f.ctx, domain.User{ID: domain.NewUserID(), Username: "member", Role: domain.RoleMember})
	mustV10(t, err)
	_, err = f.store.UpsertGrant(f.ctx, domain.Grant{
		UserID: &user.ID, RepoID: repo.ID, Permission: domain.PermRead, PathPrefix: "allowed/",
	})
	mustV10(t, err)
	var hosted []string
	for i := 0; i < v10RepositoryCount; i += 6 {
		hosted = append(hosted, fmt.Sprintf("repo-%04d", i))
	}
	payload := make([]byte, 1024)
	copy(payload, f.namespace)
	return v10ScaleFixture{f, repo, domain.Principal{
		UserID: user.ID, Username: user.Username, Role: user.Role, Authenticated: true,
	}, hosted, payload}
}

func TestLivePostgresV10ThousandRepoScale(t *testing.T) {
	f := newV10ScaleFixture(t)
	cli := f.server(t)
	var pgVersion string
	mustV10(t, f.store.Pool().QueryRow(f.ctx, "SHOW server_version").Scan(&pgVersion))
	t.Logf("scale environment: PostgreSQL %s, %d repositories, %d workers, %d-byte payload", pgVersion,
		v10RepositoryCount, v10ProtocolWorkers, len(f.payload))

	metric := func(name string, calls int, started time.Time) {
		t.Logf("V10_SCALE %s %d %.3f", name, calls, float64(time.Since(started))/float64(time.Millisecond))
	}
	started := time.Now()
	admin := domain.Principal{Role: domain.RoleAdmin, Authenticated: true}
	all, err := f.kernel.ListRepositories(f.ctx, admin, "", "")
	metric("ListRepositories_admin", 1, started)
	mustV10(t, err)
	if len(all) != v10RepositoryCount {
		t.Fatalf("admin can see %d repositories", len(all))
	}
	started = time.Now()
	visible, err := f.kernel.ListRepositories(f.ctx, f.member, "", "")
	metric("ListRepositories_scoped_member", 1, started)
	mustV10(t, err)
	if len(visible) != 1 || visible[0].ID != f.repo.ID {
		t.Fatalf("member can see wrong repositories: %+v", visible)
	}
	mustV10(t, f.authorize(v10ProtocolPath))
	if err := f.authorize("private/fixture.bin"); err == nil {
		t.Fatal("scoped authorization allowed a private path")
	}
	started = time.Now()
	repo, err := f.store.GetRepositoryByName(f.ctx, f.repo.Name)
	metric("GetRepositoryByName", 1, started)
	mustV10(t, err)
	if repo.ID != f.repo.ID {
		t.Fatalf("wrong repository: %s", repo.ID)
	}
	started = time.Now()
	stats, err := f.store.OverviewStats(f.ctx)
	metric("OverviewStats", 1, started)
	mustV10(t, err)
	if stats.Repositories != v10RepositoryCount {
		t.Fatalf("overview shows %d repositories", stats.Repositories)
	}

	f.cleanupProtocolBlobs(t, v10ProtocolPairs)
	samples := make([]time.Duration, v10ProtocolPairs)
	started = time.Now()
	err = runV10Concurrent(samples, v10ProtocolWorkers, func(i int) error { return f.protocolPair(cli, i) })
	elapsed := time.Since(started)
	mustV10(t, err)
	p50, p95, p99 := v10Percentiles(samples)
	t.Logf("V10_PROTOCOL %d %d %.3f %.2f %.3f %.3f %.3f", v10ProtocolPairs, v10ProtocolWorkers,
		float64(elapsed)/float64(time.Millisecond), float64(v10ProtocolPairs)/elapsed.Seconds(),
		v10Millis(p50), v10Millis(p95), v10Millis(p99))
	stats, err = f.store.OverviewStats(f.ctx)
	mustV10(t, err)
	if stats.Assets != v10ProtocolPairs || stats.UniqueBlobs != v10ProtocolPairs {
		t.Fatalf("concurrent uploads persisted unexpected inventory: %+v", stats)
	}
}

func BenchmarkV10ConcurrentProtocolThroughput(b *testing.B) {
	f := newV10ScaleFixture(b)
	cli := f.server(b)
	f.cleanupProtocolBlobs(b, b.N)
	benchmarkV10(b, func(i int) error { return f.protocolPair(cli, i) })
}

func BenchmarkV10ScopedRBACAuthorize(b *testing.B) {
	f := newV10ScaleFixture(b)
	benchmarkV10(b, func(_ int) error { return f.authorize(v10ProtocolPath) })
}

func (f v10ScaleFixture) authorize(path string) error {
	return f.auth.AuthorizeRepositoryScope(f.ctx, f.member, f.repo, domain.PermRead, auth.ResourceScope{Path: path})
}

func (f v10ScaleFixture) protocolPayload(i int) []byte {
	payload := bytes.Clone(f.payload)
	binary.LittleEndian.PutUint64(payload[len(payload)-8:], uint64(i))
	return payload
}

func (f v10ScaleFixture) cleanupProtocolBlobs(t testing.TB, count int) {
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		mustV10(t, runV10Concurrent(make([]time.Duration, count), v10ProtocolWorkers, func(i int) error {
			return f.deleteBlob(ctx, sha256Hex(f.protocolPayload(i)))
		}))
	})
}

func (f v10ScaleFixture) protocolPair(cli *client.Client, i int) error {
	repo := f.hosted[i%len(f.hosted)]
	path := fmt.Sprintf("allowed/fixture-%d.bin", i)
	payload := f.protocolPayload(i)
	if err := cli.UploadAsset(f.ctx, repo, path, bytes.NewReader(payload), "application/octet-stream"); err != nil {
		return err
	}
	return v10CheckDownload(f.ctx, cli, repo, path, payload)
}

func v10CheckDownload(ctx context.Context, cli *client.Client, repo, path string, payload []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cli.BaseURL+"/repository/"+repo+"/"+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+cli.Token)
	resp, err := cli.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, int64(len(payload))+1))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, payload) {
		return fmt.Errorf("GET %s/%s: status %d, body parity %t", repo, path, resp.StatusCode, bytes.Equal(body, payload))
	}
	return nil
}

func runV10Concurrent(samples []time.Duration, workers int, operation func(int) error) error {
	var wg sync.WaitGroup
	var next atomic.Int64
	var firstErr error
	var once sync.Once
	for range workers {
		wg.Go(func() {
			for i := int(next.Add(1)) - 1; i < len(samples); i = int(next.Add(1)) - 1 {
				started := time.Now()
				if err := operation(i); err != nil {
					once.Do(func() { firstErr = err })
					return
				}
				samples[i] = time.Since(started)
			}
		})
	}
	wg.Wait()
	return firstErr
}

func benchmarkV10(b *testing.B, operation func(int) error) {
	b.Helper()
	samples := make([]time.Duration, b.N)
	b.ResetTimer()
	err := runV10Concurrent(samples, v10ProtocolWorkers, operation)
	b.StopTimer()
	mustV10(b, err)
	p50, p95, p99 := v10Percentiles(samples)
	b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "ops/s")
	b.ReportMetric(v10Millis(p50), "p50-ms")
	b.ReportMetric(v10Millis(p95), "p95-ms")
	b.ReportMetric(v10Millis(p99), "p99-ms")
}

func v10Percentiles(samples []time.Duration) (time.Duration, time.Duration, time.Duration) {
	slices.Sort(samples)
	rank := func(percent int) time.Duration { return samples[(len(samples)*percent+99)/100-1] }
	return rank(50), rank(95), rank(99)
}

func v10Millis(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }
