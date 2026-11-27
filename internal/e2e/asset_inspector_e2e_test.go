package e2e

import (
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/formats/maven"
	"github.com/ccsert/arka/internal/formats/npm"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestLivePostgresRustFSAssetInspector(t *testing.T) {
	ctx, pg, admin, server, blob := newSupplyChainFixture(t, maven.New(), npm.New())
	createRepo := func(name, format string) api.Repository {
		t.Helper()
		repo, err := admin.CreateRepository(ctx, api.CreateRepositoryRequest{Name: name, Format: format, Type: "hosted"})
		mustOperations(t, err)
		return repo
	}
	repo := createRepo("inspector-maven", "maven")
	const pom = `<project><name>Inspector demo</name><description>Inspected from RustFS</description>
		<url>https://example.test</url><licenses><license><name>MIT</name></license></licenses></project>`
	jar := fmt.Sprintf("asset inspector archive %d", time.Now().UnixNano())
	const dir = "com/example/widget/1.2.3/"
	pomPath, jarPath := dir+"widget-1.2.3.pom", dir+"widget-1.2.3.jar"
	downloadPath := "/repository/" + repo.Name + "/" + jarPath

	httpClient := *server.Client()
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	request := func(method, path, body string, headers http.Header, status int) (http.Header, string) {
		t.Helper()
		r, err := http.NewRequestWithContext(ctx, method, server.URL+path, strings.NewReader(body))
		mustOperations(t, err)
		if headers != nil {
			r.Header = headers.Clone()
		}
		r.Header.Set("Authorization", "Bearer "+admin.Token)
		res, err := httpClient.Do(r)
		mustOperations(t, err)
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		mustOperations(t, err)
		if res.StatusCode != status {
			t.Fatalf("%s %s: status = %d, want %d: %s", method, path, res.StatusCode, status, data)
		}
		return res.Header, string(data)
	}
	cleanupBlob := func(content string) {
		t.Cleanup(func() { mustOperations(t, blob.Delete(context.Background(), sha256Hex([]byte(content)))) })
	}
	cleanupBlob(pom)
	cleanupBlob(jar)
	request(http.MethodPut, "/repository/"+repo.Name+"/"+pomPath, pom, nil, http.StatusCreated)
	request(http.MethodPut, downloadPath, jar, http.Header{"X-Forwarded-For": {"invalid, [2001:db8::12]:4321"}}, http.StatusCreated)
	inspect := func(cli *client.Client, repoID, path string) api.AssetDetailResponse {
		t.Helper()
		detail, err := cli.GetRepositoryAssetDetail(ctx, repoID, &client.GetRepositoryAssetDetailParams{Path: path})
		mustOperations(t, err)
		return detail
	}
	detail := inspect(admin, repo.ID, jarPath)
	asset := detail.Asset
	if asset.Uploader != "admin" || asset.UploaderIP != "2001:db8::12" || asset.Origin != "upload" ||
		asset.SHA512 != fmt.Sprintf("%x", sha512.Sum512([]byte(jar))) || asset.DownloadCount != 0 || asset.LastDownloadedAt != nil {
		t.Fatalf("invalid upload provenance: %+v", asset)
	}
	if detail.Artifact == nil || !strings.Contains(string(detail.Artifact.Attributes), "Inspected from RustFS") ||

		detail.DownloadPath != downloadPath || detail.Filename != "widget-1.2.3.jar" ||
		len(detail.UsageSnippets) != 4 || !strings.Contains(detail.UsageSnippets[0].Content, "<artifactId>widget</artifactId>") ||
		len(detail.SiblingAssets) != 1 || detail.SiblingAssets[0].Path != pomPath ||
		detail.Security == nil || detail.Security.LatestScanStatus != "unscanned" {
		t.Fatalf("invalid asset detail: %+v", detail)
	}

	var pomAttrs struct{ Licenses []string }
	mustOperations(t, json.Unmarshal(detail.Artifact.Attributes, &pomAttrs))
	if len(pomAttrs.Licenses) != 1 || pomAttrs.Licenses[0] != "MIT" {
		t.Fatalf("unexpected POM licenses: %+v", pomAttrs.Licenses)
	}

	head, _ := request(http.MethodHead, downloadPath, "", nil, http.StatusOK)
	request(http.MethodGet, downloadPath, "", http.Header{"If-None-Match": {head.Get("ETag")}}, http.StatusNotModified)
	request(http.MethodGet, downloadPath, "", http.Header{"Range": {"bytes=0-4"}}, http.StatusPartialContent)
	request(http.MethodGet, downloadPath, "", nil, http.StatusFound)
	detail = inspect(admin, repo.ID, jarPath)
	if detail.Asset.DownloadCount != 2 || detail.Asset.LastDownloadedAt == nil || !detail.Asset.UpdatedAt.Equal(asset.UpdatedAt) {
		t.Fatalf("invalid download counters: %+v", detail.Asset)
	}

	member, err := admin.CreateUser(ctx, api.CreateUserRequest{Username: "inspector-member", Password: "inspector-password", Role: "member"})
	mustOperations(t, err)
	login, err := admin.Login(ctx, api.LoginRequest{Username: member.Username, Password: "inspector-password"})
	mustOperations(t, err)
	_, err = admin.UpsertRepositoryGrant(ctx, repo.ID, api.UpsertGrantRequest{UserID: member.ID, Permission: "read", PathPrefix: pomPath})
	mustOperations(t, err)
	reader := client.New(server.URL, login.Token)
	if got := inspect(reader, repo.ID, pomPath); len(got.SiblingAssets) != 0 {
		t.Fatalf("scoped member saw forbidden siblings: %+v", got.SiblingAssets)
	}
	_, err = reader.GetRepositoryAssetDetail(ctx, repo.ID, &client.GetRepositoryAssetDetailParams{Path: jarPath})
	var problem *client.APIError
	if !errors.As(err, &problem) || problem.Status != http.StatusForbidden || problem.RequestID == "" {
		t.Fatalf("expected a 403 problem with requestId, got %v", err)
	}

	_, err = admin.UpsertRepositorySecurityPolicy(ctx, repo.ID, api.UpsertSecurityPolicyRequest{QuarantineEnabled: true, BlockUnscanned: true})
	mustOperations(t, err)
	if got := inspect(admin, repo.ID, jarPath).Security; got == nil || !got.Quarantined || got.QuarantineReason == "" {
		t.Fatalf("expected quarantine summary: %+v", got)
	}
	repoID, err := domain.ParseRepoID(repo.ID)
	mustOperations(t, err)
	saved, err := pg.GetAssetByPath(ctx, repoID, jarPath)
	mustOperations(t, err)
	now := time.Now().UTC()
	_, err = pg.SaveVulnerabilityScan(ctx, domain.VulnerabilityScan{
		ID: domain.NewVulnerabilityScanID(), RepoID: repoID, AssetID: &saved.ID, AssetPath: saved.Path,
		SHA256: saved.SHA256, Scanner: "builtin", Status: "completed", HighCount: 1, ScannedAt: &now,
		Findings: []domain.VulnerabilityFinding{{ID: "CVE-TEST", Severity: domain.SeverityHigh}},
	})
	mustOperations(t, err)
	if got := inspect(admin, repo.ID, jarPath).Security; got == nil || got.Quarantined || got.LatestScanStatus != "completed" || got.HighCount != 1 {
		t.Fatalf("expected current scan summary: %+v", got)
	}

	npmRepo := createRepo("inspector-npm", "npm")
	const archive = "npm artifact inspector test tarball"
	const tarball = "demo-1.0.0.tgz"
	cleanupBlob(archive)
	packument := fmt.Sprintf(`{"name":"demo","description":"fallback","keywords":["inspect"],"versions":{"1.0.0":{
		"name":"demo","version":"1.0.0","description":"Version description","license":"MIT",
		"author":{"name":"Arka Author"},"homepage":"https://example.test/npm"
	}},"_attachments":{"%s":{"data":"%s","content_type":"application/octet-stream"}}}`, tarball, base64.StdEncoding.EncodeToString([]byte(archive)))
	request(http.MethodPut, "/repository/"+npmRepo.Name+"/demo", packument, http.Header{"Content-Type": {"application/json"}}, http.StatusOK)
	got := inspect(admin, npmRepo.ID, "demo/-/"+tarball)
	if got.Artifact == nil || len(got.UsageSnippets) != 3 {
		t.Fatalf("invalid npm inspector detail: %+v", got)
	}
	attrs := string(got.Artifact.Attributes)
	for _, value := range []string{"Version description", "MIT", "Arka Author", "inspect", "https://example.test/npm"} {
		if !strings.Contains(attrs, value) {
			t.Fatalf("npm attributes missing %q: %s", value, attrs)
		}
	}
}
