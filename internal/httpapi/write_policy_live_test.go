package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/jackc/pgx/v5"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/events"
	"github.com/ccsert/arka/internal/formats/maven"
	"github.com/ccsert/arka/internal/formats/npm"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/spi"
	fsstore "github.com/ccsert/arka/internal/storage/fs"
	"github.com/ccsert/arka/internal/store/postgres"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestLiveWritePolicyHTTP(t *testing.T) {
	dsn := os.Getenv("ARKA_TEST_USAGE_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// Each run owns its users, pool, usage counters and audits.
	root, err := pgx.Connect(ctx, dsn)
	must(err)
	defer root.Close(context.Background())
	schema := "policy_" + strings.ReplaceAll(domain.NewRepoID().String(), "-", "")
	_, err = root.Exec(ctx, "CREATE SCHEMA "+schema)
	must(err)
	defer func() { _, err := root.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); must(err) }()
	uri, err := url.Parse(dsn)
	must(err)
	q := uri.Query()
	q.Set("search_path", schema)
	uri.RawQuery = q.Encode()
	pg, err := postgres.Open(ctx, uri.String())
	must(err)
	defer pg.Close()
	must(pg.Migrate(ctx))
	name := "policy-" + domain.NewRepoID().String()
	cfg, _ := json.Marshal(fsstore.Config{RootDir: t.TempDir()})
	pool, err := pg.CreatePool(ctx, domain.StoragePool{Name: name, Driver: "fs", Config: cfg})
	must(err)
	formats := spi.NewFormatRegistry()
	formats.MustRegister(maven.New())
	formats.MustRegister(npm.New())
	blobs := spi.NewBlobStoreRegistry()
	blobs.MustRegister("fs", fsstore.Factory)
	k := core.NewKernel(core.KernelOptions{Store: pg, Auth: auth.NewService(pg, "test-signing-key", time.Hour), Formats: formats, BlobStores: blobs, Events: events.NewBus()})
	defer k.Shutdown(context.Background())
	must(k.BootstrapAdmin(ctx, name, "test-only-password"))
	srv := httptest.NewServer(httpapi.NewServer(httpapi.ServerOptions{Kernel: k}).Handler())
	defer srv.Close()
	cli := client.New(srv.URL, "")
	token, err := cli.Login(ctx, api.LoginRequest{Username: name, Password: "test-only-password"})
	must(err)
	cli = client.New(srv.URL, token.Token)
	repo, err := cli.CreateRepository(ctx, api.CreateRepositoryRequest{Name: name, Format: "maven", Type: "hosted", PoolID: pool.ID.String()})
	must(err)
	if repo.WritePolicy != "allow" {
		t.Fatal(repo.WritePolicy)
	}
	policy := "allow_once"
	repo, err = cli.UpdateRepository(ctx, repo.ID, api.UpdateRepositoryRequest{WritePolicy: &policy})
	must(err)
	if repo.WritePolicy != policy {
		t.Fatal(repo.WritePolicy)
	}
	type result struct {
		code   int
		b      []byte
		ct, id string
		err    error
	}
	put := func(path, body string) result {
		req, _ := http.NewRequestWithContext(ctx, "PUT", srv.URL+"/repository/"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token.Token)
		resp, err := srv.Client().Do(req)
		if err != nil {
			return result{err: err}
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		return result{resp.StatusCode, raw, resp.Header.Get("Content-Type"), resp.Header.Get("X-Request-Id"), err}
	}
	check := func(r result, status int) {
		t.Helper()
		if r.err != nil || r.code != status {
			t.Fatalf("want %d, got %d %s %v", status, r.code, r.b, r.err)
		}
	}
	problem := func(r result, status int) {
		t.Helper()
		check(r, status)
		var p api.ProblemError
		must(json.Unmarshal(r.b, &p))
		if r.ct != "application/problem+json" || p.Status != status || p.RequestID == "" || p.RequestID != r.id {
			t.Fatalf("unexpected problem response %s %s", r.ct, r.b)
		}
	}
	release := name + "/org/example/demo/1/demo-1.jar"
	var responses [8]result
	var wg sync.WaitGroup
	for i := range responses {
		wg.Go(func() { responses[i] = put(release, fmt.Sprint(i)) })
	}
	wg.Wait()
	wins := 0
	for _, r := range responses {
		if r.code == 201 {
			wins++
		} else {
			problem(r, 409)
		}
	}
	repo, err = cli.GetRepository(ctx, repo.ID)
	must(err)
	if wins != 1 || repo.AssetCount != 1 || repo.TotalBytes != 1 || repo.WritePolicy != policy {
		t.Fatal(wins, repo)
	}
	snapshot := name + "/org/example/demo/2-SNAPSHOT/demo-2-SNAPSHOT.jar"
	for _, key := range []string{snapshot, name + "/org/example/demo/maven-metadata.xml"} {
		check(put(key, "one"), 201)
		check(put(key, "two"), 201)
	}
	policy = "deny"
	_, err = cli.UpdateRepository(ctx, repo.ID, api.UpdateRepositoryRequest{WritePolicy: &policy})
	must(err)
	problem(put(snapshot, "three"), 403)
	// Leave space for the tarball but not its packument. Both logical writes must roll back.
	nr, err := cli.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "n-" + name, Format: "npm", Type: "hosted", PoolID: pool.ID.String(), WritePolicy: "allow_once", QuotaBytes: 1})
	must(err)
	payload := `{"name":"demo","versions":{"1.0.0":{"name":"demo","version":"1.0.0"}},"_attachments":{"demo-1.0.0.tgz":{"content_type":"application/gzip","data":"YQ==","length":1}}}`
	check(put(nr.Name+"/demo", payload), 507)
	nr, err = cli.GetRepository(ctx, nr.ID)
	must(err)
	if nr.AssetCount != 0 || nr.TotalBytes != 0 {
		t.Fatal("partial npm publication", nr)
	}
	quota := int64(10000)
	_, err = cli.UpdateRepository(ctx, nr.ID, api.UpdateRepositoryRequest{QuotaBytes: &quota})
	must(err)
	check(put(nr.Name+"/demo", payload), 200)
	problem(put(nr.Name+"/demo", strings.Replace(payload, "YQ==", "Yg==", 1)), 409)
	npID, _ := domain.ParseRepoID(nr.ID)
	a, err := pg.GetAssetByPath(ctx, npID, "demo/packument.json")
	must(err)
	if a.SizeBytes == 0 {
		t.Fatal("missing packument")
	}
	var audit []byte
	must(pg.Pool().QueryRow(ctx, "SELECT detail FROM audit_events WHERE resource_id=$1 AND action='repository.update' ORDER BY created_at DESC LIMIT 1", repo.ID).Scan(&audit))
	if !bytes.Contains(audit, []byte("deny")) || !bytes.Contains(audit, []byte("allow_once")) {
		t.Fatal("missing policy audit detail")
	}
}
