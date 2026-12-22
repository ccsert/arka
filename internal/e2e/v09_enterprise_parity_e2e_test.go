package e2e

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/cli"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/retention"
	"github.com/ccsert/arka/internal/spi"
	s3store "github.com/ccsert/arka/internal/storage/s3"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func v09Ptr[T any](value T) *T { return &value }

func TestLivePostgresRustFSV09EnterpriseParity(t *testing.T) {
	f := newV10Fixture(t, "arka-e2e-v09-enterprise")
	originHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Authorization") != "" {
			t.Error("proxy credentials reached upstream")
		}
		w.Header().Set("Connection", "close")
		_, _ = fmt.Fprint(w, f.namespace+r.URL.Path)
	})
	plain := httptest.NewServer(originHandler)
	defer plain.Close()
	tlsOrigin := httptest.NewTLSServer(originHandler)
	defer tlsOrigin.Close()
	blobs := spi.NewBlobStoreRegistry()
	blobs.MustRegister("s3", s3store.Factory)
	kernel := core.NewKernel(core.KernelOptions{
		Store: f.store, Auth: f.auth, Formats: f.kernel.Formats(), DefaultPoolID: f.pool.ID,
		DefaultBlobStore: f.blob, BlobStores: blobs, UpstreamHTTPClient: tlsOrigin.Client(),
	})
	t.Cleanup(func() { mustV10(t, kernel.Shutdown(context.Background())) })
	ret := retention.NewService(f.store, f.store, f.store, kernel.ResolveBlobStore, nil)
	ret.SetLocker(f.store)
	ret.SetSemanticRuntime(kernel)
	arka := httptest.NewServer(httpapi.NewServer(httpapi.ServerOptions{Kernel: kernel, Enterprise: f.store, Retention: ret}).Handler())
	t.Cleanup(arka.Close)
	adminUser, err := f.store.CreateUser(f.ctx, domain.User{ID: domain.NewUserID(), Username: "v09-admin", Role: domain.RoleAdmin})
	mustV10(t, err)
	token, _, err := f.auth.IssueSessionToken(adminUser)
	mustV10(t, err)
	admin := client.New(arka.URL, token)

	runCLI := func(t *testing.T, out any, args ...string) {
		t.Helper()
		var stdout bytes.Buffer
		cmd := cli.NewRootCmd()
		cmd.SetOut(&stdout)
		cmd.SetArgs(append([]string{"--url", arka.URL, "--token", token, "--json"}, args...))
		mustV10(t, cmd.ExecuteContext(f.ctx))
		mustV10(t, json.Unmarshal(stdout.Bytes(), out))
	}

	t.Run("global search filters and scopes before pagination", func(t *testing.T) {
		public, err := admin.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "v09-public", Format: "raw", Type: "hosted", AnonymousRead: true})
		mustV10(t, err)
		private, err := admin.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "v09-private", Format: "maven", Type: "hosted"})
		mustV10(t, err)
		scoped, err := admin.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "v09-scoped", Format: "raw", Type: "hosted"})
		mustV10(t, err)
		paths := []string{"search-trackd.txt", "com/acme/search-trackd/1.0/search-trackd-1.0.jar", "allowed/search-trackd.txt", "restricted/search-trackd.txt"}
		payloads := make([][]byte, len(paths))
		for i, repo := range []api.Repository{public, private, scoped, scoped} {
			payloads[i] = []byte(fmt.Sprintf("%s-search-%d", f.namespace, i))
			mustV10(t, admin.UploadAsset(f.ctx, repo.Name, paths[i], bytes.NewReader(payloads[i]), "application/octet-stream"))
		}
		f.cleanupBlobs(t, payloads...)
		member, err := f.store.CreateUser(f.ctx, domain.User{ID: domain.NewUserID(), Username: "v09-member", Role: domain.RoleMember})
		mustV10(t, err)
		memberToken, _, err := f.auth.IssueSessionToken(member)
		mustV10(t, err)
		grant, err := admin.UpsertRepositoryGrant(f.ctx, scoped.ID, api.UpsertGrantRequest{UserID: member.ID.String(), Permission: "read", PathPrefix: "allowed/"})
		mustV10(t, err)
		anonymous := client.New(arka.URL, "")
		memberClient := client.New(arka.URL, memberToken)

		search := func(who *client.Client, params *client.SearchAssetsParams, total int64, items int) []api.SearchAssetItem {
			t.Helper()
			result, err := who.SearchAssets(f.ctx, params)
			mustV10(t, err)
			if result.Total != total || len(result.Items) != items || result.Items == nil {
				t.Fatalf("search got total=%d items=%+v, want total=%d len=%d", result.Total, result.Items, total, items)
			}
			return result.Items
		}
		q := "SEARCH-TRACKD"
		search(admin, &client.SearchAssetsParams{Q: &q}, 4, 4)
		publicItems := search(anonymous, &client.SearchAssetsParams{Q: &q}, 1, 1)
		if publicItems[0].RepoID != public.ID {
			t.Fatalf("anonymous search leaked another repository: %+v", publicItems)
		}
		memberPage := search(memberClient, &client.SearchAssetsParams{Q: &q, Limit: v09Ptr(1), Offset: v09Ptr(1)}, 2, 1)
		if memberPage[0].Path != paths[2] || memberPage[0].RepoID != scoped.ID {
			t.Fatalf("member pagination did not apply the path grant first: %+v", memberPage)
		}
		search(memberClient, &client.SearchAssetsParams{Q: v09Ptr("restricted")}, 0, 0)
		search(memberClient, &client.SearchAssetsParams{Repo: &private.ID, Sha256: v09Ptr(sha256Hex(payloads[1]))}, 0, 0)
		search(memberClient, &client.SearchAssetsParams{Repo: &scoped.Name, Offset: v09Ptr(10)}, 1, 0)
		mustV10(t, admin.DeleteRepositoryGrant(f.ctx, scoped.ID, grant.ID))
		search(memberClient, &client.SearchAssetsParams{Repo: &scoped.ID}, 0, 0)
		coordinates := search(admin, &client.SearchAssetsParams{Format: &private.Format, Repo: &private.ID,
			Namespace: v09Ptr("com.acme"), Name: v09Ptr("search-trackd"), Version: v09Ptr("1.0"), Sha256: v09Ptr(strings.ToUpper(sha256Hex(payloads[1])))}, 1, 1)[0]
		if coordinates.Name != "search-trackd" || coordinates.DownloadPath != "/repository/"+private.Name+"/"+paths[1] ||
			coordinates.AssetID == "" || coordinates.CreatedAt.IsZero() || coordinates.UpdatedAt.IsZero() {
			t.Fatalf("wrong coordinate or asset metadata: %+v", coordinates)
		}
		search(admin, &client.SearchAssetsParams{Sha1: &coordinates.SHA1, Md5: &coordinates.MD5}, 1, 1)
		var viaCLI api.SearchAssetList
		runCLI(t, &viaCLI, "search", "--q", q, "--format", "maven", "--limit", "1", "--offset", "0")
		if viaCLI.Total != 1 || len(viaCLI.Items) != 1 || viaCLI.Items[0].AssetID != coordinates.AssetID {
			t.Fatalf("CLI search returned %+v", viaCLI)
		}
		_, err = admin.UpsertRepositoryGrant(f.ctx, private.ID, api.UpsertGrantRequest{UserID: member.ID.String(), Permission: "read"})
		mustV10(t, err)
		search(memberClient, &client.SearchAssetsParams{Repo: &private.ID, Sha256: &coordinates.SHA256}, 1, 1)
		// Grants used in a search must belong to the configured identity service.
		isolatedAuth := core.NewKernel(core.KernelOptions{Store: f.store, Auth: auth.NewService(nil, "test", time.Hour), Formats: f.kernel.Formats()})
		t.Cleanup(func() { mustV10(t, isolatedAuth.Shutdown(context.Background())) })
		_, total, err := isolatedAuth.SearchAssets(f.ctx, domain.Principal{Authenticated: true, Role: domain.RoleMember, UserID: member.ID}, core.SearchAssetsQuery{Repository: private.ID})
		mustV10(t, err)
		if total != 0 {
			t.Fatalf("search consulted a different grant store: total=%d", total)
		}
	})

	t.Run("HTTP and authenticated SOCKS5 proxy through Arka", func(t *testing.T) {
		var forwarded atomic.Int64
		proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Proxy-Authorization") != "Basic dXNlcjp2MDktc2VjcmV0" || !r.URL.IsAbs() {
				w.WriteHeader(http.StatusProxyAuthRequired)
				return
			}
			forwarded.Add(1)
			request := r.Clone(r.Context())
			request.RequestURI = ""
			request.Header.Del("Proxy-Authorization")
			resp, err := http.DefaultTransport.RoundTrip(request)
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			defer resp.Body.Close()
			w.WriteHeader(resp.StatusCode)
			_, _ = io.Copy(w, resp.Body)
		}))
		defer proxy.Close()
		download := func(repo, path string) {
			t.Helper()
			var body bytes.Buffer
			mustV10(t, admin.DownloadAsset(f.ctx, repo, path, &body))
			want := f.namespace + "/" + path
			if body.String() != want {
				t.Fatalf("download = %q, want %q", body.String(), want)
			}
			f.cleanupBlobs(t, []byte(want))
		}
		var repo api.Repository
		runCLI(t, &repo, "repo", "create", "--name", "v09-forward", "--format", "raw", "--type", "proxy",
			"--upstream-url", plain.URL, "--proxy-url", proxy.URL, "--proxy-username", "user", "--proxy-password", "v09-secret")
		assertV09ProxyRedacted(t, arka.URL, token, repo.ID, true)
		download(repo.Name, "one")
		runCLI(t, &repo, "repo", "update", repo.ID, "--online=false")
		runCLI(t, &repo, "repo", "update", repo.ID, "--proxy-url", proxy.URL)
		runCLI(t, &repo, "repo", "update", repo.ID, "--online=true")
		assertV09ProxyRedacted(t, arka.URL, token, repo.ID, true)
		download(repo.Name, "two")
		if forwarded.Load() != 2 {
			t.Fatalf("HTTP forwarder saw %d authenticated requests, want 2", forwarded.Load())
		}
		cleared, err := admin.UpdateRepository(f.ctx, repo.ID, api.UpdateRepositoryRequest{Upstream: &api.UpstreamConfigInput{ClearProxyAuth: true}})
		mustV10(t, err)
		if cleared.Upstream == nil || cleared.Upstream.ProxyURL != proxy.URL || cleared.Upstream.ProxyUsername != "" {
			t.Fatal("clearing authentication must leave the proxy address configured")
		}
		assertV09ProxyRedacted(t, arka.URL, token, repo.ID, false)
		cleared, err = admin.UpdateRepository(f.ctx, repo.ID, api.UpdateRepositoryRequest{Upstream: &api.UpstreamConfigInput{
			URL: plain.URL, ProxyURL: v09Ptr(""), ProxyUsername: v09Ptr("user"), ProxyPassword: "v09-secret",
		}})
		mustV10(t, err)
		if cleared.Upstream == nil || cleared.Upstream.ProxyURL != "" || cleared.Upstream.ProxyUsername != "" {
			t.Fatal("disabling the proxy must remove the address and username")
		}
		assertV09ProxyRedacted(t, arka.URL, token, repo.ID, false)
		bad := proxy.URL[:7] + "user:v09-secret@" + proxy.URL[7:]
		_, err = admin.UpdateRepository(f.ctx, repo.ID, api.UpdateRepositoryRequest{Upstream: &api.UpstreamConfigInput{URL: plain.URL, ProxyURL: &bad}})
		if err == nil || !strings.Contains(err.Error(), "inline credentials") || strings.Contains(err.Error(), "v09-secret") {
			t.Fatalf("invalid proxy URL handling: %v", err)
		}

		// The proxy supplies DNS for the TLS origin's certificate name.
		const originHost = "example.com"
		tlsReference := strings.Replace(tlsOrigin.URL, "127.0.0.1", originHost, 1)
		socks := v09SOCKS5Proxy(t, strings.TrimPrefix(tlsOrigin.URL, "https://"), originHost)
		socksRepo, err := admin.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "v09-socks", Format: "raw", Type: "proxy",
			Upstream: &api.UpstreamConfigInput{URL: tlsReference, ProxyURL: &socks, ProxyUsername: v09Ptr("user"), ProxyPassword: "v09-secret"}})
		mustV10(t, err)
		assertV09ProxyRedacted(t, arka.URL, token, socksRepo.ID, true)
		download(socksRepo.Name, "via-socks-over-tls")
	})

	t.Run("retention patterns and physical RustFS reclamation", func(t *testing.T) {
		repo, err := admin.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "v09-retention", Format: "raw", Type: "hosted"})
		mustV10(t, err)
		target := []byte(f.namespace + "-discard")
		payloads := map[string][]byte{
			"discard.bin": target, "keep-important.bin": []byte(f.namespace + "-protected"),
			"keep.txt": []byte(f.namespace + "-text"), "tiny.bin": []byte(f.namespace[len(f.namespace)-6:]),
		}
		for path, body := range payloads {
			mustV10(t, admin.UploadAsset(f.ctx, repo.Name, path, bytes.NewReader(body), "application/octet-stream"))
		}
		targetKey, err := f.store.LookupBlobObjectKey(f.ctx, f.pool.ID, sha256Hex(target))
		mustV10(t, err)
		f.cleanupBlobs(t, payloads["keep-important.bin"], payloads["keep.txt"], payloads["tiny.bin"], target)
		_, err = admin.UpsertRepositoryRetention(f.ctx, repo.ID, api.UpsertRetentionPolicyRequest{Enabled: true, IncludeRegex: "["})
		if err == nil || !strings.Contains(err.Error(), "includeRegex is invalid") {
			t.Fatalf("invalid regex accepted: %v", err)
		}
		var policy api.RetentionPolicy
		runCLI(t, &policy, "retention", "set", repo.ID, "--include-regex", `\.bin$`, "--exclude-regex", "^keep-", "--min-size-bytes", "8")
		if !policy.Enabled || policy.IncludeRegex != `\.bin$` || policy.ExcludeRegex != "^keep-" || policy.MinSizeBytes != 8 {
			t.Fatalf("retention CLI settings lost: %+v", policy)
		}
		var planID string
		for _, dry := range []bool{true, false} {
			got, err := admin.RunRepositoryRetention(f.ctx, repo.ID, api.RetentionRunRequest{DryRun: dry, PlanID: planID})
			planID = got.PlanID
			mustV10(t, err)
			if got.DryRun != dry || got.EvaluatedCount != 4 || len(got.DeletedPaths) != 1 || got.DeletedPaths[0] != "discard.bin" || got.ReclaimedBytes != int64(len(target)) {
				t.Fatalf("retention result: %+v", got)
			}
			visible, err := admin.SearchAssets(f.ctx, &client.SearchAssetsParams{Repo: &repo.ID})
			mustV10(t, err)
			total := int64(3)
			if dry {
				total = 4
			}
			if visible.Total != total {
				t.Fatalf("retention left %d assets, want %d", visible.Total, total)
			}
		}
		exists, err := f.blob.Exists(f.ctx, targetKey)
		mustV10(t, err)
		if !exists {
			t.Fatal("retention removed physical bytes before Blob GC")
		}
		for _, dry := range []bool{true, false} {
			got, err := admin.RunBlobGC(f.ctx, api.BlobGCRequest{DryRun: dry})
			mustV10(t, err)
			if got.OrphanedBlobs != 1 || got.ReclaimedBytes != int64(len(target)) || !dry && got.DeletedBlobs != 1 {
				t.Fatalf("Blob GC result: %+v", got)
			}
			exists, err := f.blob.Exists(f.ctx, targetKey)
			mustV10(t, err)
			if exists != dry {
				t.Fatalf("Blob GC dry-run=%t: physical blob exists=%t", dry, exists)
			}
		}
	})
}

func assertV09ProxyRedacted(t *testing.T, base, token, id string, hasPassword bool) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, base+"/api/v1/repositories/"+id, nil)
	mustV10(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	mustV10(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	mustV10(t, err)
	var repo api.Repository
	mustV10(t, json.Unmarshal(body, &repo))
	if resp.StatusCode != http.StatusOK || repo.Upstream == nil || repo.Upstream.HasProxyPassword != hasPassword ||
		bytes.Contains(body, []byte(`"proxyPassword"`)) || bytes.Contains(body, []byte("v09-secret")) {
		t.Fatalf("proxy credential redaction or state check failed (HTTP status %d)", resp.StatusCode)
	}
}

func v09SOCKS5Proxy(t *testing.T, origin, host string) string {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	mustV10(t, err)
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
		if err := v09ServeSOCKS(conn, origin, host); err != nil {
			t.Error(err)
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-done
	})
	return "socks5h://" + listener.Addr().String()
}

func v09ServeSOCKS(conn net.Conn, origin, host string) error {
	expect := func(want []byte) error {
		got := make([]byte, len(want))
		if _, err := io.ReadFull(conn, got); err != nil {
			return err
		}
		if !bytes.Equal(got, want) {
			return fmt.Errorf("unexpected SOCKS5 message")
		}
		return nil
	}
	if err := expect([]byte{5, 1, 2}); err != nil {
		return err
	}
	if _, err := conn.Write([]byte{5, 2}); err != nil {
		return err
	}
	credentials := append(append([]byte{1, 4}, "user"...), 10)
	if err := expect(append(credentials, "v09-secret"...)); err != nil {
		return err
	}
	if _, err := conn.Write([]byte{1, 0}); err != nil {
		return err
	}
	endpoint, err := net.ResolveTCPAddr("tcp4", origin)
	if err != nil {
		return err
	}
	target := binary.BigEndian.AppendUint16(append([]byte{5, 1, 0, 3, byte(len(host))}, host...), uint16(endpoint.Port))
	if err := expect(target); err != nil {
		return err
	}
	upstream, err := net.DialTimeout("tcp4", origin, time.Second)
	if err != nil {
		return err
	}
	defer upstream.Close()
	if _, err := conn.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0}); err != nil {
		return err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(upstream, conn)
		_ = upstream.Close()
	}()
	_, _ = io.Copy(conn, upstream)
	_ = conn.Close()
	<-done
	return nil
}
