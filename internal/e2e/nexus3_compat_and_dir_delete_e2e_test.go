package e2e

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/cli"
	"github.com/ccsert/arka/internal/compat/nexus3"
	"github.com/ccsert/arka/internal/config"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/formats/maven"
	"github.com/ccsert/arka/internal/formats/npm"
	"github.com/ccsert/arka/internal/formats/pypi"
	"github.com/ccsert/arka/internal/formats/raw"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

type nexusAsset struct {
	ID, Repository, Format, Path, DownloadURL string
	Checksum                                  map[string]string
}

type nexusComponent struct {
	ID, Name, Version, Format string
	Assets                    []nexusAsset
}

type nexusPage[T any] struct {
	Items             []T
	ContinuationToken *string
}

func TestLiveNexus3CompatibilityAndDirectoryDeletion(t *testing.T) {
	f := newV10Fixture(t, "arka-m3-compat", raw.New(), maven.New(), npm.New(), pypi.New())
	admin := f.server(t)
	dist := t.TempDir()
	mustV10(t, os.WriteFile(filepath.Join(dist, "index.html"), []byte("spa-fallback"), 0o600))
	opts := httpapi.ServerOptions{Kernel: f.kernel, ConsoleDistDir: dist, CompatibilityPrefix: nexus3.Prefix}
	disabled := httptest.NewServer(httpapi.NewServer(opts).Handler())
	t.Cleanup(disabled.Close)
	disabledClient := client.New(disabled.URL, admin.Token)
	status, err := disabledClient.GetNexus3CompatStatus(f.ctx)
	mustV10(t, err)
	if status.Enabled || status.Routes == nil || len(status.Routes) != 0 {
		t.Fatalf("disabled status %+v", status)
	}
	for _, route := range nexus3.Routes() {
		req := nexusRequest(t, route.Method, disabled.URL+strings.ReplaceAll(route.Path, "{id}", "bogus"), nil, "")
		req.SetBasicAuth("invalid", "invalid")
		response, _ := nexusDo(t, req, 404)
		if strings.Contains(string(response), "spa-fallback") {
			t.Fatalf("disabled route returned Console HTML: %s", route.Path)
		}
	}
	opts.CompatibilityHandler = nexus3.New(f.kernel, "integration-cursor-key", 32<<20)
	opts.Nexus3CompatStatus.Enabled = true
	for _, r := range nexus3.Routes() {
		opts.Nexus3CompatStatus.Routes = append(opts.Nexus3CompatStatus.Routes, api.Nexus3CompatRoute{Method: r.Method, Path: r.Path})
	}
	enabled := httptest.NewServer(httpapi.NewServer(opts).Handler())
	t.Cleanup(enabled.Close)
	admin.BaseURL = enabled.URL
	base := enabled.URL + strings.TrimSuffix(nexus3.Prefix, "/")
	status, err = admin.GetNexus3CompatStatus(f.ctx)
	mustV10(t, err)
	if !status.Enabled || len(status.Routes) != 12 {
		t.Fatalf("enabled status %+v", status)
	}
	nexusDo(t, nexusRequest(t, "GET", base+"/status", nil, ""), 200)
	nexusDo(t, nexusRequest(t, "GET", base+"/status/writable", nil, ""), 404)
	nexusDo(t, nexusRequest(t, "GET", enabled.URL+"/v2/", nil, ""), 401)
	nexusDo(t, nexusRequest(t, "GET", enabled.URL+"/settings/example", nil, ""), 200)

	newRepo := func(name, format, policy string) api.Repository {
		t.Helper()
		repo, err := admin.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: name, Type: "hosted", Format: format, WritePolicy: policy})
		mustV10(t, err)
		return repo
	}
	rawRepo := newRepo("raw-ci", "raw", "allow_once")
	mavenRepo := newRepo("maven-ci", "maven", "allow")
	npmRepo := newRepo("npm-ci", "npm", "allow")
	pyRepo := newRepo("pypi-ci", "pypi", "allow")
	group, err := admin.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "raw-group-ci", Type: "group", Format: "raw", MemberIDs: []string{rawRepo.ID}})
	mustV10(t, err)
	user, err := admin.CreateUser(f.ctx, api.CreateUserRequest{Username: "ci-writer", Role: "member", Password: "ci-e2e-password"})
	mustV10(t, err)
	readUser, err := admin.CreateUser(f.ctx, api.CreateUserRequest{Username: "ci-reader", Role: "member", Password: "ci-e2e-password"})
	mustV10(t, err)
	selector, err := admin.CreateContentSelector(f.ctx, api.ContentSelectorInput{Name: "ci-scope", Expression: `path == '/foo/bar/a.jar' || path == '/com/example/demo/1.0/demo-1.0.jar'`})
	mustV10(t, err)
	for _, repo := range []api.Repository{rawRepo, mavenRepo} {
		_, err = admin.UpsertRepositoryGrant(f.ctx, repo.ID, api.UpsertGrantRequest{UserID: user.ID, Permission: "write", SelectorID: selector.ID})
		mustV10(t, err)
	}
	_, err = admin.UpsertRepositoryGrant(f.ctx, group.ID, api.UpsertGrantRequest{UserID: readUser.ID, Permission: "read"})
	mustV10(t, err)
	writerSession, err := admin.Login(f.ctx, api.LoginRequest{Username: "ci-writer", Password: "ci-e2e-password"})
	mustV10(t, err)
	readerSession, err := admin.Login(f.ctx, api.LoginRequest{Username: "ci-reader", Password: "ci-e2e-password"})
	mustV10(t, err)
	writer := client.New(enabled.URL, writerSession.Token)
	nativeToken, err := writer.CreateMyToken(f.ctx, api.CreateAPITokenRequest{Name: "ci-native-token"})
	mustV10(t, err)
	rateOpts := opts
	rateOpts.Hardening = config.HTTPHardening{LoginRatePerMinute: 1}
	rateServer := httptest.NewServer(httpapi.NewServer(rateOpts).Handler())
	t.Cleanup(rateServer.Close)
	for _, want := range []int{401, 429} {
		r := nexusRequest(t, "GET", rateServer.URL+nexus3.Prefix+"status", nil, "")
		r.SetBasicAuth("bad-user", "bad-password")
		nexusDo(t, r, want)
	}
	repositories, _ := nexusDo(t, nexusRequest(t, "GET", base+"/repositories", nil, nativeToken.Plaintext), 200)
	if !strings.Contains(string(repositories), `"name":"raw-ci"`) || strings.Contains(string(repositories), `"name":"npm-ci"`) {
		t.Fatalf("repository listing exposed inaccessible repositories: %s", repositories)
	}

	shared := []byte("shared-" + f.namespace)
	second := []byte("second-" + f.namespace)
	f.cleanupBlobs(t, shared, second)
	uploadRaw := func(dir, name string, content []byte, token string, want int) {
		t.Helper()
		req := nexusMultipart(t, base+"/components?repository="+rawRepo.Name, token,
			map[string]string{"raw.directory": dir, "raw.asset1.filename": name},
			map[string][]byte{"raw.asset1": content})
		nexusDo(t, req, want)
	}
	uploadRaw("foo/bar", "a.jar", shared, admin.Token, 204)
	uploadRaw("foo/bar/sub", "b.jar", second, admin.Token, 204)
	uploadRaw("foo/bar-extra", "c.jar", shared, admin.Token, 204)
	uploadRaw("foo", "bar", second, admin.Token, 204)
	hidden, _ := nexusDo(t, nexusRequest(t, "GET", base+"/search/assets?repository=raw-group-ci", nil, readerSession.Token), 200)
	if len(nexusDecode[nexusPage[nexusAsset]](t, hidden).Items) != 0 {
		t.Fatal("group grants exposed private members")
	}

	uploadRaw("foo/bar", "a.jar", []byte("different"), writer.Token, 409)
	uploadRaw("foo/bar", "hidden.jar", shared, writer.Token, 403)
	uploadRaw("foo/bar", "another.jar", shared, readerSession.Token, 403)

	rawID, err := domain.ParseRepoID(rawRepo.ID)
	mustV10(t, err)
	other := newRepo("shared-raw-ci", "raw", "allow")
	nexusDo(t, nexusMultipart(t, base+"/components?repository="+other.Name, admin.Token,
		map[string]string{"raw.directory": "unrelated", "raw.asset1.filename": "keep.jar"},
		map[string][]byte{"raw.asset1": shared}), 204)
	firstAsset, err := f.store.GetAssetByPath(f.ctx, rawID, "foo/bar/a.jar")
	mustV10(t, err)
	keptAsset, err := f.store.GetAssetByPath(f.ctx, rawID, "foo/bar-extra/c.jar")
	mustV10(t, err)
	if firstAsset.BlobID != keptAsset.BlobID {
		t.Fatal("test assets were not deduplicated")
	}
	lookup, _ := nexusDo(t, nexusRequest(t, "GET", base+"/assets?repository="+rawRepo.Name, nil, writer.Token), 200)
	restricted := nexusDecode[nexusPage[nexusAsset]](t, lookup)
	if len(restricted.Items) != 1 || restricted.Items[0].Path != "/foo/bar/a.jar" {
		t.Fatalf("scoped asset list: %+v", restricted)
	}
	a := restricted.Items[0]
	if len(a.Checksum["sha1"]) != 40 || len(a.Checksum["sha256"]) != 64 || len(a.Checksum["md5"]) != 32 {
		t.Fatalf("checksums missing: %+v", a)
	}
	getReq := nexusRequest(t, "GET", base+"/assets/"+a.ID, nil, "")
	getReq.SetBasicAuth("ci-writer", "ci-e2e-password")
	nexusDo(t, getReq, 200)
	nexusDo(t, nexusRequest(t, "GET", base+"/assets/"+a.ID, nil, ""), 404)
	nexusDo(t, nexusRequest(t, "GET", base+"/assets/"+a.ID, nil, readerSession.Token), 404)
	b, _ := nexusDo(t, nexusRequest(t, "GET", base+"/components?repository="+rawRepo.Name, nil, writer.Token), 200)
	c := nexusDecode[nexusPage[nexusComponent]](t, b)
	if len(c.Items) != 1 || len(c.Items[0].Assets) != 1 {
		t.Fatalf("scoped component list: %+v", c)
	}
	nexusDo(t, nexusRequest(t, "GET", base+"/components/"+c.Items[0].ID, nil, writer.Token), 200)

	testNexusMaven(t, base, admin.Token, writer.Token, mavenRepo)
	testNexusOtherUploads(t, base, enabled.URL, admin.Token, npmRepo.Name, pyRepo.Name)
	testNexusPagination(t, base, admin.Token, writer.Token, newRepo("paging-ci", "raw", "allow").Name, rawRepo.Name)

	input := api.PreviewDirectoryDeleteRequest{Prefix: "/foo/bar/"}
	p, err := admin.PreviewDirectoryDelete(f.ctx, rawRepo.ID, input)
	mustV10(t, err)
	if !p.Allowed || p.Prefix != "foo/bar" || p.MatchedCount != 2 || p.TotalBytes != int64(len(shared)+len(second)) ||
		!slices.Equal(p.SamplePaths, []string{"foo/bar/a.jar", "foo/bar/sub/b.jar"}) {
		t.Fatalf("admin preview %+v", p)
	}
	p, err = writer.PreviewDirectoryDelete(f.ctx, rawRepo.ID, input)
	mustV10(t, err)
	if p.Allowed || p.MatchedCount != 2 || p.DeniedCount != 1 || !slices.Equal(p.SamplePaths, []string{"foo/bar/a.jar"}) {
		t.Fatalf("selector preview %+v", p)
	}
	_, err = admin.PreviewDirectoryDelete(f.ctx, group.ID, input)
	expectArkaStatus(t, err, 409)
	execute := api.DeleteDirectoryRequest{Prefix: "foo/bar", ConfirmPrefix: "foo/bar"}
	_, err = writer.DeleteRepositoryDirectory(f.ctx, rawRepo.ID, execute)
	expectArkaStatus(t, err, 403)
	_, err = admin.DeleteRepositoryDirectory(f.ctx, rawRepo.ID, api.DeleteDirectoryRequest{Prefix: execute.Prefix, ConfirmPrefix: "foo"})
	expectArkaStatus(t, err, 400)
	_, err = admin.UpdateRepository(f.ctx, rawRepo.ID, api.UpdateRepositoryRequest{WritePolicy: new("deny")})
	mustV10(t, err)
	uploadRaw("foo/bar", "new.jar", shared, admin.Token, 403)
	nexusDo(t, nexusRequest(t, "DELETE", base+"/assets/"+a.ID, nil, admin.Token), 403)
	p, err = admin.PreviewDirectoryDelete(f.ctx, rawRepo.ID, input)
	mustV10(t, err)
	if p.Allowed || p.MatchedCount != 2 || p.DeniedCount != 2 {
		t.Fatalf("DENY preview %+v", p)
	}
	_, err = admin.DeleteRepositoryDirectory(f.ctx, rawRepo.ID, execute)
	expectArkaStatus(t, err, 403)
	_, err = admin.UpdateRepository(f.ctx, rawRepo.ID, api.UpdateRepositoryRequest{WritePolicy: new("allow_once")})
	mustV10(t, err)
	for _, bad := range []string{"/", "../foo", "x/%2e%2e/foo"} {
		_, err = admin.PreviewDirectoryDelete(f.ctx, rawRepo.ID, api.PreviewDirectoryDeleteRequest{Prefix: bad})
		expectArkaStatus(t, err, 400)
	}
	originalGeneration, err := f.store.PolicyGeneration(f.ctx, "repo:"+rawRepo.ID)
	mustV10(t, err)
	runCLI := func(flag ...string) []byte {
		t.Helper()
		cmd := cli.NewRootCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetArgs(append([]string{"--url", enabled.URL, "--token", admin.Token, "--json", "repo", "delete-directory", rawRepo.ID, "foo/bar"}, flag...))
		mustV10(t, cmd.ExecuteContext(f.ctx))
		return out.Bytes()
	}
	p = nexusDecode[api.DirectoryDeletePreviewResponse](t, runCLI("--dry-run"))
	if !p.Allowed || p.MatchedCount != 2 {
		t.Fatalf("CLI dry-run: %+v", p)
	}
	result := nexusDecode[api.DirectoryDeleteResponse](t, runCLI("--confirm", "foo/bar"))
	if result.DeletedCount != 2 || result.DeletedBytes != int64(len(shared)+len(second)) {
		t.Fatalf("CLI execute: %+v", result)
	}
	generation, err := f.store.PolicyGeneration(f.ctx, "repo:"+rawRepo.ID)
	mustV10(t, err)
	if generation <= originalGeneration {
		t.Fatal("repository metadata generation did not advance after deletion")
	}
	current, err := admin.GetRepository(f.ctx, rawRepo.ID)
	mustV10(t, err)
	if current.AssetCount != 2 || current.TotalBytes != int64(len(shared)+len(second)) {
		t.Fatalf("repository accounting after deletion: %+v", current)
	}
	for _, removed := range []string{"foo/bar/a.jar", "foo/bar/sub/b.jar"} {
		nexusDo(t, nexusRequest(t, "GET", enabled.URL+"/repository/"+rawRepo.Name+"/"+removed, nil, admin.Token), 404)
	}
	kept, err := f.store.GetAssetByPath(f.ctx, rawID, "foo/bar-extra/c.jar")
	mustV10(t, err)
	if kept.BlobID != firstAsset.BlobID {
		t.Fatal("shared blob reference changed")
	}
	served, _ := nexusDo(t, nexusRequest(t, "GET", enabled.URL+"/repository/"+rawRepo.Name+"/foo/bar-extra/c.jar", nil, admin.Token), 200)
	if !bytes.Equal(served, shared) {
		t.Fatalf("shared blob content mismatch: %q", served)
	}
	crossRepo, _ := nexusDo(t, nexusRequest(t, "GET", enabled.URL+"/repository/"+other.Name+"/unrelated/keep.jar", nil, admin.Token), 200)
	if !bytes.Equal(crossRepo, shared) {
		t.Fatalf("other repository lost its shared blob reference: %q", crossRepo)
	}
	nexusDo(t, nexusRequest(t, "GET", enabled.URL+"/repository/"+rawRepo.Name+"/foo/bar", nil, admin.Token), 200)
	nexusDo(t, nexusRequest(t, "GET", base+"/assets/"+a.ID, nil, admin.Token), 404)
	list, _ := nexusDo(t, nexusRequest(t, "GET", base+"/assets?repository="+rawRepo.Name, nil, admin.Token), 200)
	for _, a := range nexusDecode[nexusPage[nexusAsset]](t, list).Items {
		if a.Path == "/foo/bar" {
			nexusDo(t, nexusRequest(t, "DELETE", base+"/assets/"+a.ID, nil, admin.Token), 204)
			nexusDo(t, nexusRequest(t, "GET", base+"/assets/"+a.ID, nil, admin.Token), 404)
		}
	}
	audits, _, err := f.store.QueryAuditEvents(f.ctx, domain.AuditEventFilter{Action: "repository.directory.delete"})
	mustV10(t, err)
	if len(audits) != 1 || audits[0].Actor != "admin" || audits[0].RequestID == "" || audits[0].ResourceID != rawRepo.ID {
		t.Fatalf("directory audit: %+v", audits)
	}
	detail := nexusDecode[api.DirectoryDeleteResponse](t, audits[0].Detail)
	if detail != result {
		t.Fatalf("directory audit detail %+v, result %+v", detail, result)
	}
	retry, err := admin.DeleteRepositoryDirectory(f.ctx, rawRepo.ID, execute)
	mustV10(t, err)
	if retry.DeletedCount != 0 || retry.DeletedBytes != 0 {
		t.Fatalf("directory delete retry should be empty: %+v", retry)
	}

	special := newRepo("special-raw-ci", "raw", "allow")
	for _, dir := range []string{"x%_y", "xaby"} {
		nexusDo(t, nexusMultipart(t, base+"/components?repository="+special.Name, admin.Token,
			map[string]string{"raw.directory": dir, "raw.asset1.filename": "asset.jar"},
			map[string][]byte{"raw.asset1": shared}), 204)
	}
	wildcard, err := admin.DeleteRepositoryDirectory(f.ctx, special.ID, api.DeleteDirectoryRequest{Prefix: "x%_y", ConfirmPrefix: "x%_y"})
	mustV10(t, err)
	if wildcard.DeletedCount != 1 {
		t.Fatalf("literal SQL wildcard directory: %+v", wildcard)
	}
	nexusDo(t, nexusRequest(t, "GET", enabled.URL+"/repository/"+special.Name+"/xaby/asset.jar", nil, admin.Token), 200)

	_, err = admin.DeleteRepositoryDirectory(f.ctx, pyRepo.ID, api.DeleteDirectoryRequest{
		Prefix: "packages/demo/1.0", ConfirmPrefix: "packages/demo/1.0",
	})
	mustV10(t, err)
	nexusDo(t, nexusRequest(t, "GET", enabled.URL+"/repository/"+pyRepo.Name+"/simple/demo/", nil, admin.Token), 404)

}

func testNexusMaven(t *testing.T, base, admin, writer string, repo api.Repository) {
	t.Helper()
	endpoint := base + "/components?repository=" + repo.Name
	fields := map[string]string{
		"maven2.groupId": "com.example", "maven2.artifactId": "demo", "maven2.version": "1.0", "maven2.generate-pom": "true",
		"maven2.asset1.extension": "jar",
	}
	body := map[string][]byte{"maven2.asset1": []byte("compiled-bytecode")}
	nexusDo(t, nexusMultipart(t, endpoint, writer, fields, body), 403)
	missing, _ := nexusDo(t, nexusRequest(t, "GET", endpoint, nil, admin), 200)
	if got := nexusDecode[nexusPage[nexusComponent]](t, missing); len(got.Items) != 0 {
		t.Fatal("mixed-scope upload partially committed")
	}
	nexusDo(t, nexusMultipart(t, endpoint, admin, fields, body), 204)
	path := "/search?repository=" + repo.Name + "&maven.groupId=com.example&maven.artifactId=demo&sort=version"
	result, _ := nexusDo(t, nexusRequest(t, "GET", base+path, nil, admin), 200)
	components := nexusDecode[nexusPage[nexusComponent]](t, result)
	if len(components.Items) != 1 || len(components.Items[0].Assets) != 2 || components.Items[0].Format != "maven2" {
		t.Fatalf("Maven search: %+v", components)
	}
	c := components.Items[0]
	result, _ = nexusDo(t, nexusRequest(t, "GET", base+"/components/"+c.ID, nil, writer), 200)
	if got := nexusDecode[nexusComponent](t, result); len(got.Assets) != 1 {
		t.Fatalf("scoped component detail: %+v", got)
	}
	nexusDo(t, nexusRequest(t, "DELETE", base+"/components/"+c.ID, nil, writer), 403)
	query := "?repository=" + repo.Name + "&group=com.example&name=demo&version=1.0"
	nexusDo(t, nexusRequest(t, "GET", base+"/search/assets/download"+query, nil, admin), 400)
	nexusDo(t, nexusRequest(t, "GET", base+"/search/assets/download?repository="+repo.Name+"&name=missing", nil, admin), 404)
	want := query + "&maven.extension=jar&maven.classifier"
	_, headers := nexusDo(t, nexusRequest(t, "GET", base+"/search/assets/download"+want, nil, writer), 302)
	location, err := url.Parse(headers.Get("Location"))
	mustV10(t, err)
	origin, err := url.Parse(base)
	mustV10(t, err)
	got, _ := nexusDo(t, nexusRequest(t, "GET", origin.ResolveReference(location).String(), nil, writer), 200)
	if !bytes.Equal(got, body["maven2.asset1"]) {
		t.Fatalf("redirect downloaded %q", got)
	}
	nexusDo(t, nexusRequest(t, "DELETE", base+"/components/"+c.ID, nil, admin), 204)
	nexusDo(t, nexusRequest(t, "GET", base+"/components/"+c.ID, nil, admin), 404)
	delete(fields, "maven2.generate-pom")
	for _, version := range []string{"1.9", "1.10"} {
		fields["maven2.version"] = version
		nexusDo(t, nexusMultipart(t, endpoint, admin, fields, body), 204)
	}
	_, headers = nexusDo(t, nexusRequest(t, "GET", base+"/search/assets/download?repository="+repo.Name+
		"&sort=version&maven.groupId=com.example&maven.artifactId=demo&maven.extension=jar", nil, admin), 302)
	if !strings.HasSuffix(headers.Get("Location"), "/1.10/demo-1.10.jar") {
		t.Fatalf("numeric Maven version sort selected %q", headers.Get("Location"))
	}

}

func testNexusOtherUploads(t *testing.T, base, origin, token, npmRepo, pyRepo string) {
	t.Helper()
	npmArchive := nexusArchive(t, "package/package.json", `{"name":"@org/demo","version":"1.0.0","description":"test package"}`)
	npmReq := nexusMultipart(t, base+"/components?repository="+npmRepo, token, nil, map[string][]byte{"npm.asset": npmArchive})
	npmReq.Header.Set("X-Checksum-Sha256", strings.Repeat("0", 64))
	nexusDo(t, npmReq, 400)
	nexusDo(t, nexusMultipart(t, base+"/components?repository="+npmRepo, token, nil, map[string][]byte{"npm.asset": npmArchive}), 204)
	packument, _ := nexusDo(t, nexusRequest(t, "GET", origin+"/repository/"+npmRepo+"/@org/demo", nil, token), 200)
	if !strings.Contains(string(packument), `"latest":"1.0.0"`) {
		t.Fatalf("npm packument %s", packument)
	}
	pyArchive := nexusArchive(t, "demo-1.0/PKG-INFO", "Metadata-Version: 2.1\nName: demo\nVersion: 1.0\n\n")
	nexusDo(t, nexusMultipart(t, base+"/components?repository="+pyRepo, token, nil, map[string][]byte{"pypi.asset": pyArchive}), 204)
	simple, _ := nexusDo(t, nexusRequest(t, "GET", origin+"/repository/"+pyRepo+"/simple/demo/", nil, token), 200)
	if !strings.Contains(string(simple), "demo-1.0.tar.gz") {
		t.Fatalf("PyPI index %s", simple)
	}
}

func testNexusPagination(t *testing.T, base, admin, writer, repo, otherRepo string) {
	t.Helper()
	endpoint := base + "/components?repository=" + repo
	for page := range 2 {
		fields := map[string]string{"raw.directory": "paged"}
		files := make(map[string][]byte)
		for i := 1; i <= 27; i++ {
			key := fmt.Sprintf("raw.asset%d", i)
			fields[key+".filename"] = fmt.Sprintf("%02d.txt", page*27+i)
			files[key] = []byte("paged-content")
		}
		nexusDo(t, nexusMultipart(t, endpoint, admin, fields, files), 204)
	}
	path := base + "/search/assets?repository=" + repo
	first, _ := nexusDo(t, nexusRequest(t, "GET", path, nil, admin), 200)
	p := nexusDecode[nexusPage[nexusAsset]](t, first)
	if len(p.Items) != 50 || p.ContinuationToken == nil {
		t.Fatalf("first page size %d, cursor %v", len(p.Items), p.ContinuationToken)
	}
	cursor := "&continuationToken=" + url.QueryEscape(*p.ContinuationToken)
	nexusDo(t, nexusRequest(t, "GET", path+cursor, nil, writer), 400)
	nexusDo(t, nexusRequest(t, "GET", base+"/search/assets?repository="+otherRepo+cursor, nil, admin), 400)
	second, _ := nexusDo(t, nexusRequest(t, "GET", path+cursor, nil, admin), 200)
	q := nexusDecode[nexusPage[nexusAsset]](t, second)
	if len(q.Items) != 4 || q.ContinuationToken != nil {
		t.Fatalf("second page size %d, cursor %v", len(q.Items), q.ContinuationToken)
	}
	seen := make(map[string]bool)
	for _, a := range append(p.Items, q.Items...) {
		if a.Repository != repo || seen[a.ID] {
			t.Fatalf("wrong or repeated asset: %+v", a)
		}
		seen[a.ID] = true
	}
}

func nexusArchive(t *testing.T, path, metadata string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	tarWriter := tar.NewWriter(z)
	mustV10(t, tarWriter.WriteHeader(&tar.Header{Name: path, Mode: 0o644, Size: int64(len(metadata))}))
	_, err := tarWriter.Write([]byte(metadata))
	mustV10(t, err)
	mustV10(t, tarWriter.Close())
	mustV10(t, z.Close())
	return b.Bytes()
}

func nexusMultipart(t *testing.T, endpoint, token string, params map[string]string, files map[string][]byte) *http.Request {
	t.Helper()
	var b bytes.Buffer
	form := multipart.NewWriter(&b)
	for key, v := range params {
		mustV10(t, form.WriteField(key, v))
	}
	for key, b := range files {
		name := "upload.blob"
		switch key {
		case "npm.asset":
			name = "demo-1.0.0.tgz"
		case "pypi.asset":
			name = "demo-1.0.tar.gz"
		}
		file, err := form.CreateFormFile(key, name)
		mustV10(t, err)
		_, err = file.Write(b)
		mustV10(t, err)
	}
	mustV10(t, form.Close())
	r := nexusRequest(t, "POST", endpoint, &b, token)
	r.Header.Set("Content-Type", form.FormDataContentType())
	return r
}

func nexusRequest(t *testing.T, method, endpoint string, body io.Reader, token string) *http.Request {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), method, endpoint, body)
	mustV10(t, err)
	if token != "" {
		if strings.HasPrefix(token, "arkat_") {
			r.Header.Set("Authorization", token)
		} else {
			r.Header.Set("Authorization", "Bearer "+token)
		}
	}
	return r
}

func nexusDo(t *testing.T, req *http.Request, want int) ([]byte, http.Header) {
	t.Helper()
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noRedirect.Do(req)
	mustV10(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	mustV10(t, err)
	if resp.StatusCode != want {
		t.Fatalf("%s %s = %d, want %d: %s", req.Method, req.URL, resp.StatusCode, want, body)
	}
	return body, resp.Header
}

func nexusDecode[T any](t *testing.T, b []byte) T {
	t.Helper()
	var out T
	mustV10(t, json.Unmarshal(b, &out))
	return out
}
