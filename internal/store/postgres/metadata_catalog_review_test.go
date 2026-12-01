package postgres

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/events"
	"github.com/ccsert/arka/internal/formats/apt"
	"github.com/ccsert/arka/internal/formats/pypi"
	"github.com/ccsert/arka/internal/spi"
)

func TestLiveMetadataCatalogBatchAuditWithOneConnection(t *testing.T) {
	writer, repo, dsn := publicationFixture(t, "pypi")
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	params := u.Query()
	params.Set("pool_max_conns", "1")
	u.RawQuery = params.Encode()
	bus := events.NewBus()
	k, reader := catalogKernelWithEvents(t, writer, repo, u.String(), pypi.New(), bus)
	a := catalogPut(t, k, repo, "packages/demo/1/demo.whl", []byte("one"))
	b := catalogPut(t, k, repo, "packages/demo/1/other.whl", []byte("two"))
	catalogPolicy(t, writer, repo, func(p *domain.SecurityPolicy) {
		p.LicensePolicy.Mode = domain.LicenseAudit
		p.LicensePolicy.BlockUnknown = true
	})
	count := 0
	bus.Subscribe(func(ctx context.Context, ev spi.Event) {
		if ev.Action != "asset.download.license_evaluated" {
			return
		}
		if err := reader.InsertAuditEvent(ctx, domain.AuditEvent{Action: ev.Action, ResourceType: ev.ResourceType,
			ResourceID: ev.ResourceID, Actor: ev.Actor, Outcome: ev.Outcome, Detail: ev.Detail}); err != nil {
			t.Errorf("persist license audit in the single-connection pool: %v", err)
			return
		}
		count++
	})
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := k.EvaluateMetadataDownloads(ctx, repo, []domain.Asset{a, b}, func(_ int, err error) error { return err }); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("wrote %d audit events, want 2", count)
	}
}

func TestLiveMetadataCatalogNestedGroupQueryCounts(t *testing.T) {
	for _, tc := range []struct {
		name     string
		driver   spi.FormatDriver
		index    string
		kind     domain.RepoType
		gzipOnly bool
	}{
		{"pypi", pypi.New(), "simple/demo/", domain.RepoTypeHosted, false},
		{"apt", apt.New(), "dists/stable/Release", domain.RepoTypeProxy, false},
		{"apt-gz-only", apt.New(), "dists/stable/Release", domain.RepoTypeProxy, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writer, seed, dsn := publicationFixture(t, tc.driver.Descriptor().Name)
			k, reader := catalogKernel(t, writer, seed, dsn, tc.driver)
			user, err := writer.CreateUser(t.Context(), domain.User{ID: domain.NewUserID(), Username: seed.Name, Role: domain.RoleMember})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _, _ = writer.pool.Exec(context.Background(), "DELETE FROM users WHERE id=$1", user.ID) })
			actor := domain.Principal{UserID: user.ID, Username: user.Username, Role: user.Role, Authenticated: true, AuthMethod: "session"}
			private := func(repo domain.Repository) domain.Repository {
				t.Helper()
				repo.AnonymousRead = false
				saved, err := writer.UpdateRepository(t.Context(), repo)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := writer.UpsertGrant(t.Context(), domain.Grant{RepoID: saved.ID, UserID: &user.ID, Permission: domain.PermRead}); err != nil {
					t.Fatal(err)
				}
				return saved
			}
			var components []string
			for i := range 32 {
				components = append(components, fmt.Sprintf("comp%02d", i))
			}
			var gzUpstream *httptest.Server
			if tc.gzipOnly {
				gzUpstream = httptest.NewServer(http.NotFoundHandler())
				t.Cleanup(gzUpstream.Close)
			}
			var leaves []domain.RepoID
			for i := range 8 {
				leafRepo := catalogRepo(t, writer, seed, tc.kind)
				if tc.gzipOnly {
					leafRepo.Upstream = &domain.UpstreamConfig{
						URL:                 gzUpstream.URL,
						MetadataCacheTTLSec: 300,
						NegativeCacheTTLSec: 0,
					}
				}
				leaf := private(leafRepo)
				leaves = append(leaves, leaf.ID)
				name := fmt.Sprintf("item%d", i)
				if tc.kind == domain.RepoTypeHosted {
					catalogPut(t, k, leaf, "packages/demo/1/"+name+".whl", []byte(name))
					continue
				}
				release := fmt.Sprintf("Suite: stable\nComponents: %s\nArchitectures: amd64\n\n", strings.Join(components, " "))
				asset := catalogPut(t, k, leaf, tc.index, []byte(release))
				if i == 0 {
					// Cover an upstream freshness boundary as well as durable inputs.
					if _, err := reader.pool.Exec(t.Context(), "UPDATE assets SET cached_at=now() WHERE id=$1", asset.ID); err != nil {
						t.Fatal(err)
					}
				}
				for _, component := range components {
					path := "dists/stable/" + component + "/binary-amd64/Packages"
					data := fmt.Sprintf("Package: %s-%s\nVersion: 1\nArchitecture: amd64\nFilename: pool/%s/%s.deb\n\n", name, component, component, name)
					payload := []byte(data)
					if tc.gzipOnly {
						path += ".gz"
						var buf bytes.Buffer
						zw := gzip.NewWriter(&buf)
						_, _ = zw.Write(payload)
						_ = zw.Close()
						payload = buf.Bytes()
					}
					pkgAsset := catalogPut(t, k, leaf, path, payload)
					if tc.gzipOnly && i == 0 {
						if _, err := reader.pool.Exec(t.Context(), "UPDATE assets SET cached_at=now() WHERE id=$1", pkgAsset.ID); err != nil {
							t.Fatal(err)
						}
					}
				}
			}
			var firstGET, first304 int
			for _, n := range []int{1, 8} {
				inner := private(catalogRepo(t, writer, seed, domain.RepoTypeGroup, leaves[:n]...))
				outer := private(catalogRepo(t, writer, seed, domain.RepoTypeGroup, inner.ID))
				entry, _ := catalogGET(t, tc.driver, k, k, outer, actor, tc.index, "", 200)
				if tc.kind == domain.RepoTypeProxy && !strings.Contains(entry.Body.String(), "comp31/binary-amd64/Packages") {
					t.Fatal("release did not include all 32 components")
				}
				etag := entry.Header().Get("ETag")
				_, hot := catalogGET(t, tc.driver, k, k, outer, actor, tc.index, "", 200)
				_, conditional := catalogGET(t, tc.driver, k, k, outer, actor, tc.index, etag, 304)
				t.Logf("%d leaves: hot GET %d SQL, conditional GET %d SQL", n, hot, conditional)
				if hot > 8 || conditional > 8 {
					t.Fatalf("hot group used %d/%d SQL round trips", hot, conditional)
				}
				if n == 1 {
					firstGET, first304 = hot, conditional
				} else if hot != firstGET || conditional != first304 {
					t.Fatalf("hot group SQL grew from %d/%d to %d/%d", firstGET, first304, hot, conditional)
				}
			}
		})
	}
}

func TestLiveMetadataCatalogSharedEvidenceScopes(t *testing.T) {
	writer, seed, _ := publicationFixture(t, "pypi")
	ordinary := catalogRepo(t, writer, seed, domain.RepoTypeHosted)
	licensed := catalogRepo(t, writer, seed, domain.RepoTypeHosted)
	group := catalogRepo(t, writer, seed, domain.RepoTypeGroup, ordinary.ID)
	catalogPolicy(t, writer, licensed, func(p *domain.SecurityPolicy) { p.LicensePolicy.Mode = domain.LicenseAudit })
	catalogPolicy(t, writer, group, func(p *domain.SecurityPolicy) {
		p.QuarantineEnabled, p.GroupScanReuse = true, true
	})
	revision := func(repo domain.Repository) string {
		t.Helper()
		value, _, err := writer.ReadMetadataCatalogRevision(t.Context(), repo.ID)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	generation := func(scope string) int64 {
		t.Helper()
		value, err := writer.PolicyGeneration(t.Context(), scope)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	ordinaryBefore, groupBefore, licensedBefore := revision(ordinary), revision(group), revision(licensed)
	key := fmt.Sprintf("%064x", seed.ID.UUID[:])
	t.Cleanup(func() {
		_, _ = writer.pool.Exec(context.Background(), "DELETE FROM scanner_artifact_evidence WHERE sha256=$1", key)
	})
	const insert = `INSERT INTO scanner_artifact_evidence
		(sha256,input_profile,scanner_engine,engine_version,database_version,database_built_at,findings,cyclonedx,spdx)
		VALUES ($1,'test','trivy','1','1',now(),'[]','{}','{}') ON CONFLICT DO NOTHING`
	if _, err := writer.pool.Exec(t.Context(), insert, key); err != nil {
		t.Fatal(err)
	}
	groupAfter := revision(group)
	if groupAfter == groupBefore || revision(ordinary) != ordinaryBefore || revision(licensed) != licensedBefore {
		t.Fatal("changed findings invalidated an unrelated view or missed the sharing group")
	}
	findings, legacy := generation("metadata-shared-findings"), generation("metadata-shared-evidence")
	if _, err := writer.pool.Exec(t.Context(), insert, key); err != nil {
		t.Fatal(err)
	}
	if generation("metadata-shared-findings") != findings || generation("metadata-shared-evidence") != legacy || revision(group) != groupAfter {
		t.Fatal("conflicting insert advanced the shared revision")
	}
	if _, err := writer.pool.Exec(t.Context(), "UPDATE scanner_artifact_evidence SET findings=findings WHERE sha256=$1", key); err != nil {
		t.Fatal(err)
	}
	if generation("metadata-shared-findings") != findings {
		t.Fatal("no-op update advanced the shared revision")
	}
	if _, err := writer.pool.Exec(t.Context(), `INSERT INTO scanner_asset_licenses
		(sha256,input_profile,engine_version,database_version,evidence) VALUES ($1,'test','1','1','{}')`, key); err != nil {
		t.Fatal(err)
	}
	if revision(licensed) == licensedBefore || revision(ordinary) != ordinaryBefore || revision(group) != groupAfter {
		t.Fatal("changed license evidence invalidated an unrelated view or missed the audited repository")
	}
}

func TestLiveMetadataCatalogRejectsRevokedAuthenticatedToken(t *testing.T) {
	writer, repo, dsn := publicationFixture(t, "pypi")
	repo.AnonymousRead = true
	repo, err := writer.UpdateRepository(t.Context(), repo)
	if err != nil {
		t.Fatal(err)
	}
	driver := pypi.New()
	k, reader := catalogKernel(t, writer, repo, dsn, driver)
	catalogPut(t, k, repo, "packages/demo/1/demo.whl", []byte("payload"))
	user, err := writer.CreateUser(t.Context(), domain.User{ID: domain.NewUserID(), Username: repo.Name, Role: domain.RoleMember})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = writer.pool.Exec(context.Background(), "DELETE FROM users WHERE id=$1", user.ID) })
	raw := "arkat_" + strings.ReplaceAll(repo.Name, "-", "")
	token, err := writer.CreateAPIToken(t.Context(), domain.APIToken{ID: domain.NewTokenID(), UserID: user.ID,
		Name: "catalog test", TokenPrefix: "arkat_test", TokenHash: auth.HashAPIToken(raw), Scopes: []string{"read"}})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/repository/"+repo.Name+"/simple/demo/", nil)
	req.Header.Set("Authorization", "Bearer "+raw)
	svc := auth.NewService(reader, "catalog-test", time.Hour)
	actor, err := svc.AuthenticateRequest(t.Context(), req)
	if err != nil || actor.APITokenID != token.ID {
		t.Fatalf("authenticated token missing identity: %v", err)
	}
	first, _ := catalogGET(t, driver, k, k, repo, actor, "simple/demo/", "", 200)
	tag := first.Header().Get("ETag")
	catalogGET(t, driver, k, k, repo, actor, "simple/demo/", tag, 304)
	actor, err = svc.AuthenticateRequest(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	// Authentication completed on the reader before the writer revoked the
	// token. The next call starts with that principal and reads its first revision.
	if err := writer.RevokeAPIToken(t.Context(), token.ID); err != nil {
		t.Fatal(err)
	}
	catalogGET(t, driver, k, k, repo, actor, "simple/demo/", "", 401)
	catalogGET(t, driver, k, k, repo, actor, "simple/demo/", tag, 401)
}

type catalogObjectOpenRuntime struct {
	*core.Kernel
	opened func(context.Context) error
}

func (rt catalogObjectOpenRuntime) GetAsset(ctx context.Context, repo domain.Repository, path string) (domain.Asset, io.ReadCloser, error) {
	asset, body, err := rt.Kernel.GetAsset(ctx, repo, path)
	if err == nil {
		if err = rt.opened(ctx); err != nil {
			body.Close()
			return asset, nil, err
		}
	}
	return asset, body, err
}

func TestLiveMetadataCatalogRechecksTokenAfterStoredObjectOpen(t *testing.T) {
	writer, seed, dsn := publicationFixture(t, "apt")
	repo := catalogRepo(t, writer, seed, domain.RepoTypeProxy)
	repo.AnonymousRead = false
	repo, err := writer.UpdateRepository(t.Context(), repo)
	if err != nil {
		t.Fatal(err)
	}
	driver := apt.New()
	k, reader := catalogKernel(t, writer, repo, dsn, driver)
	const path = "dists/stable/Release"
	const body = "Suite: stable\nComponents: main\nArchitectures: amd64\n"
	asset := catalogPut(t, k, repo, path, []byte(body))
	user, err := writer.CreateUser(t.Context(), domain.User{ID: domain.NewUserID(), Username: repo.Name, Role: domain.RoleMember})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = writer.pool.Exec(context.Background(), "DELETE FROM users WHERE id=$1", user.ID) })
	if _, err := writer.UpsertGrant(t.Context(), domain.Grant{RepoID: repo.ID, UserID: &user.ID, Permission: domain.PermRead}); err != nil {
		t.Fatal(err)
	}
	raw := "arkat_" + strings.ReplaceAll(repo.Name, "-", "")
	token, err := writer.CreateAPIToken(t.Context(), domain.APIToken{ID: domain.NewTokenID(), UserID: user.ID,
		Name: "catalog stored test", TokenPrefix: "arkat_test", TokenHash: auth.HashAPIToken(raw), Scopes: []string{"read"}})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/repository/"+repo.Name+"/"+path, nil)
	req.Header.Set("Authorization", "Bearer "+raw)
	actor, err := auth.NewService(reader, "catalog-test", time.Hour).AuthenticateRequest(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	opened := false
	rt := catalogObjectOpenRuntime{Kernel: k, opened: func(ctx context.Context) error {
		opened = true
		return writer.RevokeAPIToken(ctx, token.ID)
	}}
	etag := fmt.Sprintf("%q", asset.SHA256)
	catalogGET(t, driver, rt, k, repo, actor, path, etag, 304)
	if opened {
		t.Fatal("stored 304 opened the object")
	}
	denied, _ := catalogGET(t, driver, rt, k, repo, actor, path, "", 401)
	if !opened || denied.Header().Get("ETag") != "" || strings.Contains(denied.Body.String(), body) {
		t.Fatalf("invalid stored response after object open: opened=%v headers=%v body=%q", opened, denied.Header(), denied.Body.String())
	}
}

func TestLiveMetadataCatalogSharedEvidenceConcurrentLockOrder(t *testing.T) {
	writer, seed, dsn := publicationFixture(t, "pypi")
	watcher, err := Open(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(watcher.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	fixture := func(variant byte) domain.ScannerEvidence {
		return domain.ScannerEvidence{SHA256: fmt.Sprintf("%064x", append(seed.ID.UUID[:], variant)), InputProfile: "test",
			Engine: "trivy", EngineVersion: "1", DBVersion: "1", DBBuiltAt: time.Now(), CycloneDX: []byte("{}"), SPDX: []byte("{}")}
	}
	older, newer := fixture(0), fixture(1)
	t.Cleanup(func() {
		_, err := writer.pool.Exec(context.Background(), "DELETE FROM scanner_artifact_evidence WHERE sha256 IN ($1,$2)", older.SHA256, newer.SHA256)
		if err != nil {
			t.Error(err)
		}
	})
	const insert = `INSERT INTO scanner_artifact_evidence
		(sha256,input_profile,scanner_engine,engine_version,database_version,database_built_at,findings,cyclonedx,spdx)
		VALUES ($1,$2,$3,$4,$5,$6,'[]',$7,$8) ON CONFLICT DO NOTHING`
	if _, err := writer.pool.Exec(ctx, insert, older.SHA256, older.InputProfile, older.Engine, older.EngineVersion, older.DBVersion, older.DBBuiltAt, older.CycloneDX, older.SPDX); err != nil {
		t.Fatal(err)
	}
	first, err := writer.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Rollback(context.Background())
	second, err := writer.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Rollback(context.Background())
	if _, err := first.Exec(ctx, insert, newer.SHA256, newer.InputProfile, newer.Engine, newer.EngineVersion, newer.DBVersion, newer.DBBuiltAt, newer.CycloneDX, newer.SPDX); err != nil {
		t.Fatal(err)
	}
	owner, waiter := first.Conn().PgConn().PID(), second.Conn().PgConn().PID()
	var wg sync.WaitGroup
	defer func() {
		cancel()
		wg.Wait()
	}()
	completed := make(chan error, 1)
	wg.Go(func() {
		if err := completeMissingLicenseEvidence(ctx, second, older); err != nil {
			completed <- err
			return
		}
		completed <- second.Commit(ctx)
	})
	// Wait for the legacy repair to contend on the shared revision. Under
	// the old order it already held the license revision when it blocked.
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
waitForLock:
	for {
		var waiting bool
		if err := watcher.pool.QueryRow(ctx, "SELECT $1::int = ANY(pg_blocking_pids($2))", int32(owner), int32(waiter)).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case err := <-completed:
			t.Fatalf("repair finished before contention was established: %v", err)
		case <-ticker.C:
		case <-ctx.Done():
			break waitForLock
		}
	}
	if err := ctx.Err(); err != nil {
		t.Fatal(err)
	}
	if err := saveLicenseEvidence(ctx, first, newer); err != nil {
		t.Fatal(err)
	}
	if err := first.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-completed; err != nil {
		t.Fatal(err)
	}
	var written int
	if err := watcher.pool.QueryRow(ctx, "SELECT count(*) FROM scanner_asset_licenses WHERE sha256 IN ($1,$2)", older.SHA256, newer.SHA256).Scan(&written); err != nil || written != 2 {
		t.Fatalf("persisted %d license rows: %v", written, err)
	}
}

func TestLiveMetadataCatalogAggregateRefreshesExpiredProxyInputs(t *testing.T) {
	writer, seed, dsn := publicationFixture(t, "apt")
	const releasePath = "dists/stable/Release"
	const packagePath = "dists/stable/main/binary-amd64/Packages"
	var upstreamReads atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/"+packagePath {
			http.NotFound(w, r)
			return
		}
		upstreamReads.Add(1)
		_, _ = io.WriteString(w, "Package: demo-new\nVersion: 1\nArchitecture: amd64\nFilename: pool/demo-new.deb\n\n")
	}))
	t.Cleanup(upstream.Close)
	proxy := catalogRepo(t, writer, seed, domain.RepoTypeProxy)
	proxy.Upstream = &domain.UpstreamConfig{URL: upstream.URL, MetadataCacheTTLSec: 2}
	proxy, err := writer.UpdateRepository(t.Context(), proxy)
	if err != nil {
		t.Fatal(err)
	}
	group := catalogRepo(t, writer, seed, domain.RepoTypeGroup, proxy.ID)
	driver := apt.New()
	k, _ := catalogKernel(t, writer, seed, dsn, driver)
	catalogPut(t, k, proxy, releasePath, []byte("Suite: stable\nComponents: main\nArchitectures: amd64\n\n"))
	asset := catalogPut(t, k, proxy, packagePath, []byte("Package: demo-old\nVersion: 1\nArchitecture: amd64\nFilename: pool/demo-old.deb\n\n"))
	var cachedAt time.Time
	if err := writer.pool.QueryRow(t.Context(), "UPDATE assets SET cached_at=clock_timestamp() WHERE id=$1 RETURNING cached_at", asset.ID).Scan(&cachedAt); err != nil {
		t.Fatal(err)
	}
	actor := domain.AnonymousPrincipal()
	first, _ := catalogGET(t, driver, k, k, group, actor, releasePath, "", 200)
	etag := first.Header().Get("ETag")
	catalogGET(t, driver, k, k, group, actor, releasePath, etag, 304)
	if upstreamReads.Load() != 0 {
		t.Fatal("fresh proxy input was fetched again")
	}
	time.Sleep(time.Until(cachedAt.Add(2*time.Second)) + 20*time.Millisecond)
	refreshed, _ := catalogGET(t, driver, k, k, group, actor, releasePath, etag, 200)
	if refreshed.Header().Get("ETag") == etag || upstreamReads.Load() != 1 {
		t.Fatalf("expired proxy input was not refreshed exactly once; reads=%d", upstreamReads.Load())
	}
}
