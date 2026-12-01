package e2e

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/config"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/security"
	"github.com/ccsert/arka/internal/spi"
	fsstore "github.com/ccsert/arka/internal/storage/fs"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestLiveFilesystemAcceleratedDownload(t *testing.T) {
	f := newOperationsFixture(t)
	pool, err := f.auth.CreateStoragePool(f.ctx, api.CreateStoragePoolRequest{
		Name: "accel-pool", Driver: "fs", RootDir: t.TempDir(), FSAccelEnabled: new(true), FSAccelPrefix: "/internal-blobs",
	})
	mustOperations(t, err)
	if !pool.Config.FSAccelEnabled || pool.Config.FSAccelHeader != "X-Accel-Redirect" {
		t.Fatalf("wrong offload view: %+v", pool.Config)
	}
	for _, prefix := range []string{"/internal/../other", "/inside\r\nX-Header: injected"} {
		_, err := f.auth.UpdateStoragePool(f.ctx, pool.ID, api.UpdateStoragePoolRequest{FSAccelPrefix: &prefix})
		if !operationProblem(err, http.StatusBadRequest, "invalid_input") {
			t.Fatalf("unsafe offload URI: %v", err)
		}
	}
	repo, err := f.auth.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "accel", Format: "raw", Type: "hosted", PoolID: pool.ID})
	mustOperations(t, err)
	const payload = "proxy download"
	mustOperations(t, f.auth.UploadAsset(f.ctx, repo.Name, "path/test.txt", strings.NewReader(payload), "text/plain"))
	mustOperations(t, f.auth.UploadAsset(f.ctx, repo.Name, "path/hidden.txt", strings.NewReader(payload), "text/plain"))
	group, err := f.auth.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "accel-group", Format: "raw", Type: "group", MemberIDs: []string{repo.ID}})
	mustOperations(t, err)
	const memberPassword = "fs-accel-e2e-password"
	member, err := f.auth.CreateUser(f.ctx, api.CreateUserRequest{Username: "accel-reader", Role: "member", Password: memberPassword})
	mustOperations(t, err)
	login, err := f.auth.Login(f.ctx, api.LoginRequest{Username: member.Username, Password: memberPassword})
	mustOperations(t, err)
	securityService := security.NewService(f.db, f.db, f.kernel.ResolveBlobStore, nil)
	blobs := spi.NewBlobStoreRegistry()
	blobs.MustRegister("fs", fsstore.Factory)
	guarded := core.NewKernel(core.KernelOptions{Store: f.db, Auth: f.kernel.Auth(), Formats: f.kernel.Formats(),
		BlobStores: blobs, DownloadGuard: securityService, DefaultPoolID: f.defaultPool.ID})
	t.Cleanup(func() { mustOperations(t, guarded.Shutdown(f.ctx)) })
	trusted := httptest.NewServer(httpapi.NewServer(httpapi.ServerOptions{
		Kernel: guarded, Security: f.db, SecurityService: securityService,
		Hardening: config.HTTPHardening{TrustedProxies: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}},
	}).Handler())
	defer trusted.Close()

	repoID, err := domain.ParseRepoID(repo.ID)
	mustOperations(t, err)
	asset, err := f.db.GetAssetByPath(f.ctx, repoID, "path/test.txt")
	mustOperations(t, err)
	storageKey := asset.ObjectKey()
	const rel = "/repository/accel/path/test.txt"
	const hiddenRel = "/repository/accel/path/hidden.txt"
	const groupRel = "/repository/accel-group/path/test.txt"
	offload := "/internal-blobs/" + storageKey[:2] + "/" + storageKey[2:4] + "/" + storageKey
	for _, tc := range []struct {
		name, base, path, method, token, byteRange, wantOffload, wantBody string
		wantStatus                                                        int
	}{
		{"trusted", trusted.URL, rel, "GET", f.auth.Token, "", offload, "", 200},
		{"direct with spoofed forwarding hop", f.auth.BaseURL, rel, "GET", f.auth.Token, "", "", payload, 200},
		{"unauthenticated", trusted.URL, rel, "GET", "", "", "", "", 401},
		{"range", trusted.URL, rel, "GET", f.auth.Token, "bytes=0-4", "", "proxy", 206},
		{"head", trusted.URL, rel, "HEAD", f.auth.Token, "", "", "", 200},
		{"authenticated without grant", trusted.URL, rel, "GET", login.Token, "", "", "", 403},
		{"selector permits", trusted.URL, rel, "GET", login.Token, "", offload, "", 200},
		{"selector denies same digest", trusted.URL, hiddenRel, "GET", login.Token, "", "", "", 403},
		{"group trusted", trusted.URL, groupRel, "GET", f.auth.Token, "", offload, "", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "selector permits" {
				selector, err := f.auth.CreateContentSelector(f.ctx, api.ContentSelectorInput{Name: "accel-" + repo.ID, Expression: `path == '/path/test.txt'`})
				mustOperations(t, err)
				_, err = f.auth.UpsertRepositoryGrant(f.ctx, repo.ID, api.UpsertGrantRequest{SelectorID: selector.ID, Permission: "read", UserID: member.ID})
				mustOperations(t, err)
			}
			req, err := http.NewRequestWithContext(f.ctx, tc.method, tc.base+tc.path, nil)
			mustOperations(t, err)
			if tc.token != "" {
				req.Header.Set("Authorization", "Bearer "+tc.token)
			}
			req.Header.Set("X-Forwarded-For", "127.0.0.1")
			if tc.byteRange != "" {
				req.Header.Set("Range", tc.byteRange)
			}
			res, err := http.DefaultClient.Do(req)
			mustOperations(t, err)
			defer res.Body.Close()
			body, err := io.ReadAll(res.Body)
			mustOperations(t, err)
			if res.StatusCode != tc.wantStatus || res.Header.Get("X-Accel-Redirect") != tc.wantOffload {
				t.Fatalf("unexpected status or offload: %d %q", res.StatusCode, res.Header.Get("X-Accel-Redirect"))
			}
			if tc.wantOffload != "" && res.Header.Get("Content-Disposition") != "attachment; filename=test.txt" {
				t.Fatalf("unsafe or missing offload disposition: %v", res.Header)
			}
			if tc.wantStatus < 400 && (string(body) != tc.wantBody || res.Header.Get("ETag") != fmt.Sprintf(`"%s"`, asset.SHA256) || res.Header.Get("Content-Type") != "text/plain") {
				t.Fatalf("wrong response body or metadata headers: %q %v", body, res.Header)
			}
		})
	}
	assertQuarantined := func(t *testing.T, repoID, path string) {
		t.Helper()
		cli := client.New(trusted.URL, f.auth.Token)
		_, err := cli.UpsertRepositorySecurityPolicy(f.ctx, repoID, api.UpsertSecurityPolicyRequest{ScannerDriver: "grype", ScannerExecution: "sidecar",
			QuarantineEnabled: true, BlockUnscanned: true})
		mustOperations(t, err)
		req, err := http.NewRequestWithContext(f.ctx, "GET", trusted.URL+path, nil)
		mustOperations(t, err)
		req.Header.Set("Authorization", "Bearer "+f.auth.Token)
		res, err := http.DefaultClient.Do(req)
		mustOperations(t, err)
		defer res.Body.Close()
		if res.StatusCode != 403 || res.Header.Get("X-Accel-Redirect") != "" || res.Header.Get("X-Arka-Error-Code") != "quarantined" {
			t.Fatalf("quarantine leaked a filesystem offload: %d %v", res.StatusCode, res.Header)
		}
	}
	t.Run("group_sidecar_quarantine", func(t *testing.T) {
		assertQuarantined(t, group.ID, groupRel)
	})
	t.Run("member_sidecar_quarantine", func(t *testing.T) {
		assertQuarantined(t, repo.ID, rel)
	})
}
