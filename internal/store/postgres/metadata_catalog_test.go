package postgres

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/formats/apt"
	"github.com/ccsert/arka/internal/formats/pypi"
	"github.com/ccsert/arka/internal/formats/rpm"
	"github.com/ccsert/arka/internal/security"
	"github.com/ccsert/arka/internal/spi"
	storagefs "github.com/ccsert/arka/internal/storage/fs"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type catalogSQLCount struct{}
type catalogSQLTracer struct{}

func (catalogSQLTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	if n, ok := ctx.Value(catalogSQLCount{}).(*atomic.Int64); ok {
		n.Add(1)
	}
	return ctx
}
func (catalogSQLTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// Expose the old inventory and guard capabilities without the revision cache
// and batched data paths, while still running the same driver and database.
type catalogLegacyRuntime struct {
	spi.Runtime
	spi.RepositoryAssetWalker
	spi.DownloadGuard
}

func catalogKernel(t *testing.T, writer *Store, repo domain.Repository, dsn string, format spi.FormatDriver) (*core.Kernel, *Store) {
	t.Helper()
	return catalogKernelWithEvents(t, writer, repo, dsn, format, nil)
}

func catalogKernelWithEvents(t *testing.T, writer *Store, repo domain.Repository, dsn string, format spi.FormatDriver, bus spi.EventBus) (*core.Kernel, *Store) {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Tracer = catalogSQLTracer{}
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	reader := &Store{pool: pool, keys: writer.keys, advisorySlots: make(chan struct{}, 1)}
	t.Cleanup(reader.Close)
	bs, err := storagefs.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	blobs := spi.NewBlobStoreRegistry()
	blobs.MustRegister("fs", func(context.Context, json.RawMessage) (spi.BlobStore, error) { return bs, nil })
	reg := spi.NewFormatRegistry()
	reg.MustRegister(format)
	kernel := core.NewKernel(core.KernelOptions{Store: reader, Formats: reg, BlobStores: blobs, DefaultPoolID: repo.PoolID, DefaultBlobStore: bs,
		Auth: auth.NewService(reader, "catalog-test", time.Hour), DownloadGuard: security.NewService(reader, reader, nil, bus)})
	kernel.ConfigureStoredEgress(reader)
	t.Cleanup(func() {
		if err := kernel.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return kernel, reader
}

func catalogGET(t *testing.T, driver spi.FormatDriver, runtime spi.Runtime, kernel *core.Kernel, repo domain.Repository, actor domain.Principal, path, etag string, status int) (*httptest.ResponseRecorder, int) {
	t.Helper()
	var queries atomic.Int64
	ctx := context.WithValue(t.Context(), catalogSQLCount{}, &queries)
	ctx = auth.WithPrincipal(ctx, actor)
	ctx = kernel.ProtocolAssetContext(ctx, repo, path)
	req := httptest.NewRequest(http.MethodGet, "/repository/"+repo.Name+"/"+path, nil).WithContext(ctx)
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	res := httptest.NewRecorder()
	driver.Serve(res, req, spi.ProtocolRequest{Repository: repo, RelPath: path, Principal: actor}, runtime)
	if res.Code != status {
		t.Fatalf("GET %s status = %d, want %d: %s", path, res.Code, status, res.Body.String())
	}
	return res, int(queries.Load())
}

func catalogPut(t *testing.T, kernel *core.Kernel, repo domain.Repository, path string, data []byte) domain.Asset {
	t.Helper()
	a, err := kernel.PutAsset(t.Context(), spi.PutAssetRequest{Repository: repo, RelPath: path, Body: bytes.NewReader(data)})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func catalogPolicy(t *testing.T, store *Store, repo domain.Repository, edit func(*domain.SecurityPolicy)) {
	t.Helper()
	_, err := store.UpdateSecurityPolicy(t.Context(), repo.ID, func(p domain.SecurityPolicy) (domain.SecurityPolicy, error) {
		if p.ID.IsZero() {
			p = security.DefaultPolicy(repo.ID)
			p.ID = domain.NewSecurityPolicyID()
		}
		edit(&p)
		return p, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestLiveMetadataCatalogQueryCounts(t *testing.T) {
	for _, tc := range []struct {
		driver spi.FormatDriver
		index  string
	}{
		{apt.New(), "dists/stable/main/binary-all/Packages"},
		{rpm.New(), "repodata/repomd.xml"},
		{pypi.New(), "simple/demo/"},
	} {
		t.Run(tc.driver.Descriptor().Name, func(t *testing.T) {
			format := tc.driver.Descriptor().Name
			writer, repo, dsn := publicationFixture(t, format)
			repo.AnonymousRead = true
			repo, err := writer.UpdateRepository(t.Context(), repo)
			if err != nil {
				t.Fatal(err)
			}
			k, _ := catalogKernel(t, writer, repo, dsn, tc.driver)
			catalogPolicy(t, writer, repo, func(p *domain.SecurityPolicy) { p.QuarantineEnabled = true })
			old := catalogLegacyRuntime{k, k, k}
			actor := domain.AnonymousPrincipal()
			var fixedGET, fixed304 int
			for i := 1; i <= 128; i++ {
				name := fmt.Sprintf("item%03d", i)
				switch format {
				case "apt":
					catalogPut(t, k, repo, "pool/main/"+name+"_1_all.deb", catalogDeb(t, name))
				case "rpm":
					catalogPut(t, k, repo, "packages/"+name+"-1-1.noarch.rpm", catalogRPM(name))
				case "pypi":
					catalogPut(t, k, repo, "packages/demo/1/"+name+".tar.gz", []byte(name))
				}
				if i != 1 && i != 128 {
					continue
				}
				expected, _ := catalogGET(t, tc.driver, old, k, repo, actor, tc.index, "", 200)
				current, cold := catalogGET(t, tc.driver, k, k, repo, actor, tc.index, "", 200)
				token := expected.Header().Get("ETag")
				if token == "" || token != current.Header().Get("ETag") || expected.Body.String() != current.Body.String() {
					t.Fatal("catalog changed the representation")
				}
				_, priorGET := catalogGET(t, tc.driver, old, k, repo, actor, tc.index, "", 200)
				_, prior304 := catalogGET(t, tc.driver, old, k, repo, actor, tc.index, token, 304)
				_, newGET := catalogGET(t, tc.driver, k, k, repo, actor, tc.index, "", 200)
				_, new304 := catalogGET(t, tc.driver, k, k, repo, actor, tc.index, token, 304)
				t.Logf("%d assets: hot GET %d -> %d SQL, conditional GET %d -> %d SQL, rebuild with warm renderer %d SQL", i, priorGET, newGET, prior304, new304, cold)
				if i == 1 {
					fixedGET, fixed304 = newGET, new304
				} else if newGET != fixedGET || new304 != fixed304 || priorGET < 128 || prior304 < 128 ||
					newGET >= priorGET || new304 >= prior304 || cold > 16 {
					t.Fatalf("unexpected scaling: hot GET %d and 304 %d, prior %d and %d, rebuild %d", newGET, new304, priorGET, prior304, cold)
				}
			}
		})
	}
}

func catalogDeb(t *testing.T, name string) []byte {
	t.Helper()
	var compressed bytes.Buffer
	gz := gzip.NewWriter(&compressed)
	writer := tar.NewWriter(gz)
	data := fmt.Sprintf("Package: %s\nVersion: 1\nArchitecture: all\nDescription: test\n", name)
	if err := writer.WriteHeader(&tar.Header{Name: "./control", Mode: 0644, Size: int64(len(data))}); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write([]byte(data)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	archive.WriteString("!<arch>\n")
	for _, part := range []struct {
		name string
		data []byte
	}{{"debian-binary/", []byte("2.0\n")}, {"control.tar.gz/", compressed.Bytes()}} {
		fmt.Fprintf(&archive, "%-16s%-12d%-6d%-6d%-8o%-10d%c\n", part.name, 0, 0, 0, 0644, len(part.data), 96)
		archive.Write(part.data)
		if len(part.data)%2 != 0 {
			archive.WriteByte('\n')
		}
	}
	return archive.Bytes()
}

func catalogRPM(name string) []byte {
	raw := make([]byte, 96)
	copy(raw, []byte{0xed, 0xab, 0xee, 0xdb, 3})
	raw = append(raw, 0x8e, 0xad, 0xe8, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)
	raw = append(raw, 0x8e, 0xad, 0xe8, 1, 0, 0, 0, 0)
	var indexes, values []byte
	for _, tag := range []struct {
		id   uint32
		text string
	}{{1000, name}, {1001, "1"}, {1002, "1"}, {1022, "noarch"}} {
		for _, n := range []uint32{tag.id, 6, uint32(len(values)), 1} {
			indexes = binary.BigEndian.AppendUint32(indexes, n)
		}
		values = append(append(values, tag.text...), 0)
	}
	raw = binary.BigEndian.AppendUint32(raw, 4)
	raw = binary.BigEndian.AppendUint32(raw, uint32(len(values)))
	return append(append(raw, indexes...), values...)
}

func catalogRepo(t *testing.T, store *Store, seed domain.Repository, kind domain.RepoType, members ...domain.RepoID) domain.Repository {
	t.Helper()
	id := domain.NewRepoID()
	repo, err := store.CreateRepository(t.Context(), domain.Repository{ID: id, Name: id.String(), Format: seed.Format,
		Type: kind, PoolID: seed.PoolID, Online: true, AnonymousRead: true, MemberIDs: members,
		Upstream: func() *domain.UpstreamConfig {
			if kind == domain.RepoTypeProxy {
				return &domain.UpstreamConfig{URL: "https://catalog.example"}
			}
			return nil
		}()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.DeleteRepository(context.Background(), repo.ID); err != nil {
			t.Error(err)
		}
	})
	return repo
}

func TestLiveMetadataCatalogCrossReplicaInvalidation(t *testing.T) {
	writer, first, dsn := publicationFixture(t, "pypi")
	first.AnonymousRead = true
	first, err := writer.UpdateRepository(t.Context(), first)
	if err != nil {
		t.Fatal(err)
	}
	second := catalogRepo(t, writer, first, domain.RepoTypeHosted)
	group := catalogRepo(t, writer, first, domain.RepoTypeGroup, first.ID, second.ID)
	driver := pypi.New()
	k, _ := catalogKernel(t, writer, first, dsn, driver)
	actor := domain.AnonymousPrincipal()
	const path = "packages/demo/1/demo-1.tar.gz"
	const index = "simple/demo/"
	a := catalogPut(t, k, first, path, []byte("first"))
	b := catalogPut(t, k, second, path, []byte("second"))
	read := func(etag string, status int) *httptest.ResponseRecorder {
		r, _ := catalogGET(t, driver, k, k, group, actor, index, etag, status)
		return r
	}
	etag := read("", 200).Header().Get("ETag")
	read(etag, 304)
	// Keep passing the same older group struct, as a request already routed to
	// this replica might do. Ordered members must come from the primary.
	groupUpdate := group
	groupUpdate.MemberIDs = []domain.RepoID{second.ID, first.ID}
	if _, err := writer.UpdateRepository(t.Context(), groupUpdate); err != nil {
		t.Fatal(err)
	}
	res := read(etag, 200)
	if !strings.Contains(res.Body.String(), b.SHA256) || strings.Contains(res.Body.String(), a.SHA256) {
		t.Fatalf("stale group member preference: %s", res.Body.String())
	}
	etag = res.Header().Get("ETag")
	catalogPolicy(t, writer, group, func(p *domain.SecurityPolicy) {
		p.QuarantineEnabled, p.RequireSignature = true, true
	})
	blocked := http.StatusForbidden
	read(etag, blocked)
	sign := func(asset domain.Asset) domain.AssetSignature {
		t.Helper()
		signature, err := writer.CreateAssetSignature(t.Context(), domain.AssetSignature{ID: domain.NewAssetSignatureID(),
			RepoID: asset.RepoID, AssetID: &asset.ID, AssetPath: asset.Path, SHA256: asset.SHA256, Scheme: "pgp",
			Signature: "test", Payload: json.RawMessage(`{}`), PayloadRaw: []byte{}, TrustedBy: "test", Verified: true})
		if err != nil {
			t.Fatal(err)
		}
		return signature
	}
	sign(a)
	signature := sign(b)
	read(etag, 304)
	if err := writer.DeleteAssetSignature(t.Context(), b.RepoID, signature.ID); err != nil {
		t.Fatal(err)
	}
	read(etag, blocked)
	sign(b)
	read(etag, 304)
	scan := domain.VulnerabilityScan{ID: domain.NewVulnerabilityScanID(), RepoID: b.RepoID, AssetID: &b.ID,
		AssetPath: b.Path, SHA256: b.SHA256, Scanner: "builtin", Status: "completed", CriticalCount: 1,
		Findings: []domain.VulnerabilityFinding{{ID: "CVE-2026-0001", Severity: domain.SeverityCritical}}}
	if _, err := writer.SaveVulnerabilityScan(t.Context(), scan); err != nil {
		t.Fatal(err)
	}
	read(etag, blocked)
	expires := time.Now().Add(1200 * time.Millisecond)
	if _, err := writer.CreateQuarantineAllowlist(t.Context(), domain.QuarantineAllowlist{ID: domain.NewQuarantineAllowlistID(),
		RepoID: group.ID, CVEID: "CVE-2026-0001", Reason: "temporary", CreatedBy: "test", ExpiresAt: &expires}); err != nil {
		t.Fatal(err)
	}
	read(etag, 304)
	time.Sleep(time.Until(expires) + 20*time.Millisecond)
	read(etag, blocked)

	// A separate private repo exercises selector edits and grant revocation
	// without sharing a warmed private response with an anonymous reader.
	private := catalogRepo(t, writer, first, domain.RepoTypeHosted)
	private.AnonymousRead = false
	private, err = writer.UpdateRepository(t.Context(), private)
	if err != nil {
		t.Fatal(err)
	}
	user, err := writer.CreateUser(t.Context(), domain.User{ID: domain.NewUserID(), Username: private.Name, Role: domain.RoleMember})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = writer.pool.Exec(context.Background(), "DELETE FROM users WHERE id=$1", user.ID) })
	selector, err := writer.SaveContentSelector(t.Context(), domain.ContentSelector{Name: private.Name,
		Expression: `path =^ "/simple/" or path =^ "/packages/demo/"`}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = writer.pool.Exec(context.Background(), "DELETE FROM content_selectors WHERE id=$1", selector.ID)
	})
	grant, err := writer.UpsertGrant(t.Context(), domain.Grant{RepoID: private.ID, UserID: &user.ID, SelectorID: &selector.ID, Permission: domain.PermRead})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.DeleteGrant(context.Background(), private.ID, grant.ID) })
	catalogPut(t, k, private, path, []byte("private content"))
	member := domain.Principal{UserID: user.ID, Username: user.Username, Role: user.Role, Authenticated: true, AuthMethod: "session"}
	res, _ = catalogGET(t, driver, k, k, private, member, index, "", 200)
	etag = res.Header().Get("ETag")
	catalogGET(t, driver, k, k, private, member, index, etag, 304)
	catalogGET(t, driver, k, k, private, actor, index, etag, 401)
	selector.Expression = `path =^ "/simple/"`
	if _, err := writer.SaveContentSelector(t.Context(), selector, func(context.Context, domain.RepoID) error { return nil }); err != nil {
		t.Fatal(err)
	}
	catalogGET(t, driver, k, k, private, member, index, etag, 404)
	if err := writer.DeleteGrant(t.Context(), private.ID, grant.ID); err != nil {
		t.Fatal(err)
	}
	catalogGET(t, driver, k, k, private, member, index, etag, 403)
}

func TestLiveMetadataCatalogCooldownAndRouting(t *testing.T) {
	writer, seed, dsn := publicationFixture(t, "pypi")
	proxy := catalogRepo(t, writer, seed, domain.RepoTypeProxy)
	proxy.ProxyPolicy.MinimumReleaseAgeMinutes = 1
	proxy, err := writer.UpdateRepository(t.Context(), proxy)
	if err != nil {
		t.Fatal(err)
	}
	driver := pypi.New()
	k, _ := catalogKernel(t, writer, seed, dsn, driver)
	actor := domain.AnonymousPrincipal()
	const index = "simple/demo/"
	key := fmt.Sprintf("%s.arka-index-%x", index, sha256.Sum256([]byte("true "+proxy.Upstream.URL+"/"+index)))
	deadline := time.Now().Add(1500 * time.Millisecond)
	payload := fmt.Sprintf(`{"files":[{"filename":"mature.whl","url":"https://catalog.example/mature.whl","upload-time":%q},{"filename":"cooling.whl","url":"https://catalog.example/cooling.whl","upload-time":%q}]}`,
		deadline.Add(-time.Hour).Format(time.RFC3339Nano), deadline.Add(-time.Minute).Format(time.RFC3339Nano))
	catalogPut(t, k, proxy, key, []byte(payload))
	r, _ := catalogGET(t, driver, k, k, proxy, actor, index, "", 200)
	etag := r.Header().Get("ETag")
	if !strings.Contains(r.Body.String(), "mature.whl") || strings.Contains(r.Body.String(), "cooling.whl") {
		t.Fatalf("unexpected initial view: %s", r.Body.String())
	}
	catalogGET(t, driver, k, k, proxy, actor, index, etag, 304)
	time.Sleep(time.Until(deadline) + 20*time.Millisecond)
	r, _ = catalogGET(t, driver, k, k, proxy, actor, index, etag, 200)
	if !strings.Contains(r.Body.String(), "cooling.whl") {
		t.Fatalf("newly mature file missing: %s", r.Body.String())
	}
	rule, err := writer.SaveRoutingRule(t.Context(), domain.RoutingRule{Name: proxy.Name, Mode: "block",
		Matchers: []string{`/packages/demo/upstream/cooling\.whl`}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = writer.pool.Exec(ctx, "UPDATE repositories SET routing_rule_id=NULL WHERE id=$1", proxy.ID)
		_ = writer.DeleteRoutingRule(ctx, rule.ID)
	})
	etag = r.Header().Get("ETag")
	proxy.RoutingRuleID = &rule.ID
	if _, err := writer.UpdateRepository(t.Context(), proxy); err != nil {
		t.Fatal(err)
	}
	r, _ = catalogGET(t, driver, k, k, proxy, actor, index, etag, 200)
	if strings.Contains(r.Body.String(), "cooling.whl") {
		t.Fatalf("stale routing view: %s", r.Body.String())
	}
	rule.Matchers = []string{`/packages/demo/upstream/unrelated\.whl`}
	if _, err := writer.SaveRoutingRule(t.Context(), rule); err != nil {
		t.Fatal(err)
	}
	r, _ = catalogGET(t, driver, k, k, proxy, actor, index, r.Header().Get("ETag"), 200)
	if !strings.Contains(r.Body.String(), "cooling.whl") {
		t.Fatalf("edited routing rule did not invalidate the view: %s", r.Body.String())
	}
}
