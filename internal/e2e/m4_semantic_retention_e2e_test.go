package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/formats/maven"
	"github.com/ccsert/arka/internal/formats/oci"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/retention"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestLiveM4SemanticRetention(t *testing.T) {
	f := newV10Fixture(t, "arka-m4-retention", maven.New(), oci.New())
	cleanup := retention.NewService(f.store, f.store, f.store, f.kernel.ResolveBlobStore, nil)
	cleanup.SetLocker(f.store)
	cleanup.SetSemanticRuntime(f.kernel)
	server := httptest.NewServer(httpapi.NewServer(httpapi.ServerOptions{Kernel: f.kernel, Enterprise: f.store, Retention: cleanup}).Handler())
	t.Cleanup(server.Close)
	user, err := f.store.CreateUser(f.ctx, domain.User{ID: domain.NewUserID(), Username: "m4-admin", Role: domain.RoleAdmin})
	mustV10(t, err)
	token, _, err := f.auth.IssueSessionToken(user)
	mustV10(t, err)
	cli := client.New(server.URL, token)
	request := func(t *testing.T, method, path, ct string, body []byte, status int) ([]byte, http.Header) {
		t.Helper()
		req, err := http.NewRequestWithContext(f.ctx, method, server.URL+path, bytes.NewReader(body))
		mustV10(t, err)
		req.Header.Set("Authorization", "Bearer "+token)
		if ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		resp, err := server.Client().Do(req)
		mustV10(t, err)
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		mustV10(t, err)
		if resp.StatusCode != status {
			t.Fatalf("%s %s: status %d, want %d: %s", method, path, resp.StatusCode, status, raw)
		}
		return raw, resp.Header
	}
	run := func(t *testing.T, repo api.Repository, keep int, grouping string, verify func(t *testing.T, preview api.RetentionRunResult)) api.RetentionRunResult {
		t.Helper()
		configured, err := cli.UpsertRepositoryRetention(f.ctx, repo.ID, api.UpsertRetentionPolicyRequest{Enabled: true, KeepLastVersions: keep})
		mustV10(t, err)
		reloaded, err := cli.GetRepositoryRetention(f.ctx, repo.ID)
		mustV10(t, err)
		if configured.VersionGrouping != grouping || reloaded.VersionGrouping != grouping || reloaded.KeepLastVersions != keep {
			t.Fatalf("policy grouping: configured=%+v reloaded=%+v", configured, reloaded)
		}
		preview, err := cli.RunRepositoryRetention(f.ctx, repo.ID, api.RetentionRunRequest{DryRun: true})
		mustV10(t, err)
		if !preview.DryRun || preview.Semantic == nil || preview.Semantic.Grouping != grouping {
			t.Fatalf("preview: %+v", preview)
		}
		verify(t, preview)
		// The checks above download a candidate. A confirmation made before
		// that activity must not remove it, even for grouped formats.
		_, err = cli.RunRepositoryRetention(f.ctx, repo.ID, api.RetentionRunRequest{PlanID: preview.PlanID})
		expectArkaStatus(t, err, http.StatusConflict)
		// A shared policy must select exactly the same complete builds and
		// digests, even with a second independently bound protection scope.
		_, err = cli.UpsertRepositoryRetention(f.ctx, repo.ID, api.UpsertRetentionPolicyRequest{Enabled: false, KeepLastVersions: keep})
		mustV10(t, err)
		for _, definition := range []api.PublishRetentionDefinitionRequest{
			{Name: grouping, KeepLatest: keep, AllPaths: true},
			{Name: grouping + "-protect", ProtectOnly: true, PathPrefix: "pinned/"},
		} {
			d, err := cli.PublishRetentionDefinition(f.ctx, definition)
			mustV10(t, err)
			mustV10(t, cli.ChangeRetentionBindings(f.ctx, d.ID, api.ChangeRetentionBindingsRequest{Action: "attach", RepoIDs: []string{repo.ID}}))
		}
		fresh, err := cli.RunRepositoryRetention(f.ctx, repo.ID, api.RetentionRunRequest{DryRun: true})
		mustV10(t, err)
		live, err := cli.RunRepositoryRetention(f.ctx, repo.ID, api.RetentionRunRequest{PlanID: fresh.PlanID})
		mustV10(t, err)
		if live.DryRun || !reflect.DeepEqual(preview.Semantic, live.Semantic) || !slices.Equal(preview.DeletedPaths, live.DeletedPaths) {
			t.Fatalf("preview/live mismatch: %+v / %+v", preview, live)
		}
		return live
	}
	t.Run("maven", func(t *testing.T) {
		repo, err := cli.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "snapshots", Format: "maven", Type: "hosted", WritePolicy: "allow_once"})
		mustV10(t, err)
		const dir = "com/acme/demo/1.0-SNAPSHOT/"
		prefix := "/repository/" + repo.Name + "/" + dir
		metadata := []byte(`<metadata><groupId>com.acme</groupId><artifactId>demo</artifactId><version>1.0-SNAPSHOT</version><versioning><snapshot><timestamp>20261128.010000</timestamp><buildNumber>1</buildNumber></snapshot><lastUpdated>20261128010000</lastUpdated></versioning></metadata>`)
		request(t, http.MethodPut, prefix+"maven-metadata.xml", "application/xml", metadata, http.StatusCreated)
		request(t, http.MethodPut, prefix+"maven-metadata.xml.sha256", "text/plain", []byte(sha256Hex(metadata)), http.StatusCreated)
		var builds [][]string
		for i := 1; i <= 4; i++ {
			var parts []string
			for _, extension := range []string{".jar", ".pom", "-sources.jar", "-javadoc.jar"} {
				file := fmt.Sprintf("demo-1.0-20261128.0%d0000-%d%s", i, i, extension)
				body := []byte("fixture " + file)
				request(t, http.MethodPut, prefix+file, "application/octet-stream", body, http.StatusCreated)
				request(t, http.MethodPut, prefix+file+".sha256", "text/plain", []byte(sha256Hex(body)), http.StatusCreated)
				parts = append(parts, dir+file, dir+file+".sha256")
			}
			builds = append(builds, parts)
		}
		before, beforeHeaders := request(t, http.MethodGet, prefix+"maven-metadata.xml", "", nil, http.StatusOK)
		_, err = cli.UpsertRepositoryRetention(f.ctx, repo.ID, api.UpsertRetentionPolicyRequest{
			Enabled: true, KeepLastVersions: 2, ExcludeRegex: `-20261128\.010000-1\.jar$`,
		})
		mustV10(t, err)
		filtered, err := cli.RunRepositoryRetention(f.ctx, repo.ID, api.RetentionRunRequest{DryRun: true})
		mustV10(t, err)
		filteredPaths := slices.Clone(builds[1])
		slices.Sort(filteredPaths)
		if filtered.Semantic == nil || filtered.Semantic.RetainedGroups != 3 || !slices.Equal(filteredPaths, filtered.DeletedPaths) {
			t.Fatalf("Maven partially excluded build should remain intact: %+v", filtered)
		}
		live := run(t, repo, 2, "maven_snapshot_build", func(t *testing.T, preview api.RetentionRunResult) {
			want := append(slices.Clone(builds[0]), builds[1]...)
			slices.Sort(want)
			if preview.Semantic.RetainedGroups != 2 || preview.Semantic.DeletedGroups != 2 || preview.DeletedAssets != int64(len(want)) || !slices.Equal(want, preview.DeletedPaths) {
				t.Fatalf("Maven preview: %+v, paths %q", preview.Semantic, preview.DeletedPaths)
			}
			for _, file := range builds[0] {
				request(t, http.MethodGet, prefix+strings.TrimPrefix(file, dir), "", nil, http.StatusOK)
			}
		})
		id, err := domain.ParseRepoID(repo.ID)
		mustV10(t, err)
		assets, count, err := f.store.ListAssets(f.ctx, id, dir, 100, 0)
		mustV10(t, err)
		want := append(slices.Clone(builds[2]), builds[3]...)
		want = append(want, dir+"maven-metadata.xml", dir+"maven-metadata.xml.sha256")
		slices.Sort(want)
		var remaining []string
		for _, row := range assets {
			remaining = append(remaining, row.Path)
		}
		slices.Sort(remaining)
		if count != int64(len(want)) || !slices.Equal(want, remaining) {
			t.Fatalf("Maven retained paths %q, want %q", remaining, want)
		}
		after, headers := request(t, http.MethodGet, prefix+"maven-metadata.xml", "", nil, http.StatusOK)
		parsed, err := maven.ParseMavenMetadata(after)
		mustV10(t, err)
		if bytes.Equal(before, after) || headers.Get("ETag") == beforeHeaders.Get("ETag") || parsed.Versioning.Snapshot == nil || parsed.Versioning.Snapshot.BuildNumber != 4 || len(parsed.Versioning.SnapshotVersions) != 4 {
			t.Fatalf("Maven metadata revision: %s", after)
		}
		for _, part := range parsed.Versioning.SnapshotVersions {
			if part.Value != "1.0-20261128.040000-4" {
				t.Fatalf("metadata points at a stale build: %+v", part)
			}
		}
		checksum, _ := request(t, http.MethodGet, prefix+"maven-metadata.xml.sha256", "", nil, http.StatusOK)
		if string(checksum) != sha256Hex(after) {
			t.Fatalf("Maven metadata checksum %s", checksum)
		}
		t.Logf("Maven retained=%d deleted=%d asset rows deleted=%d revised snapshot=%+v", live.Semantic.RetainedGroups, live.Semantic.DeletedGroups, live.DeletedAssets, parsed.Versioning.Snapshot)
	})
	t.Run("oci", func(t *testing.T) {
		repo, err := cli.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "images", Format: "oci", Type: "hosted"})
		mustV10(t, err)
		const manifestType = "application/vnd.oci.image.manifest.v1+json"
		const indexType = "application/vnd.oci.image.index.v1+json"
		base := "/v2/" + repo.Name + "/sample/demo/"
		type platform struct {
			Architecture string `json:"architecture"`
			OS           string `json:"os"`
		}
		type descriptor struct {
			Digest    string    `json:"digest"`
			Size      int       `json:"size"`
			MediaType string    `json:"mediaType"`
			Platform  *platform `json:"platform,omitempty"`
		}
		pushBlob := func(data string) descriptor {
			digest := "sha256:" + sha256Hex([]byte(data))
			request(t, http.MethodPost, base+"blobs/uploads/?digest="+digest, "application/octet-stream", []byte(data), http.StatusCreated)
			return descriptor{Digest: digest, Size: len(data), MediaType: "application/octet-stream"}
		}
		baseValue := "shared base " + f.namespace
		shared, obsolete := pushBlob(baseValue), pushBlob("obsolete layer "+f.namespace)
		config, newer := pushBlob("image config "+f.namespace), pushBlob("new layer "+f.namespace)
		manifest := func(layers ...descriptor) []byte {
			b, err := json.Marshal(struct {
				SchemaVersion int          `json:"schemaVersion"`
				MediaType     string       `json:"mediaType"`
				Config        descriptor   `json:"config"`
				Layers        []descriptor `json:"layers"`
			}{2, manifestType, config, layers})
			mustV10(t, err)
			return b
		}
		armLayer := pushBlob("arm64 layer " + f.namespace)
		old, amd64, arm64 := manifest(shared, obsolete), manifest(shared, newer), manifest(armLayer)
		request(t, http.MethodPut, base+"manifests/old", manifestType, old, http.StatusCreated)
		var children []descriptor
		for _, image := range []struct {
			architecture string
			manifest     []byte
		}{{"amd64", amd64}, {"arm64", arm64}} {
			digest := "sha256:" + sha256Hex(image.manifest)
			request(t, http.MethodPut, base+"manifests/"+digest, manifestType, image.manifest, http.StatusCreated)
			children = append(children, descriptor{Digest: digest, Size: len(image.manifest), MediaType: manifestType, Platform: &platform{Architecture: image.architecture, OS: "linux"}})
		}
		index, err := json.Marshal(struct {
			SchemaVersion int          `json:"schemaVersion"`
			MediaType     string       `json:"mediaType"`
			Manifests     []descriptor `json:"manifests"`
		}{2, indexType, children})
		mustV10(t, err)
		for _, tag := range []string{"latest", "stable"} {
			request(t, http.MethodPut, base+"manifests/"+tag, indexType, index, http.StatusCreated)
		}
		live := run(t, repo, 1, "oci_manifest_digest", func(t *testing.T, preview api.RetentionRunResult) {
			if preview.Semantic.RetainedGroups != 1 || preview.Semantic.DeletedGroups != 1 || preview.Semantic.ProtectedSharedLayers != 1 {
				t.Fatalf("OCI preview: %+v, paths %q", preview.Semantic, preview.DeletedPaths)
			}
			request(t, http.MethodGet, base+"manifests/old", "", nil, http.StatusOK)
		})
		request(t, http.MethodGet, base+"manifests/old", "", nil, http.StatusNotFound)
		request(t, http.MethodGet, base+"manifests/sha256:"+sha256Hex(old), "", nil, http.StatusNotFound)
		request(t, http.MethodGet, base+"blobs/"+obsolete.Digest, "", nil, http.StatusNotFound)
		for _, ref := range []string{"latest", "stable", children[0].Digest, children[1].Digest} {
			request(t, http.MethodGet, base+"manifests/"+ref, "", nil, http.StatusOK)
		}
		payload, _ := request(t, http.MethodGet, base+"blobs/"+shared.Digest, "", nil, http.StatusOK)
		if string(payload) != baseValue {
			t.Fatalf("shared layer changed: %q", payload)
		}
		request(t, http.MethodGet, base+"blobs/"+config.Digest, "", nil, http.StatusOK)
		t.Logf("OCI retained=%d deleted=%d protected shared layers=%d exact bytes=%d", live.Semantic.RetainedGroups, live.Semantic.DeletedGroups, live.Semantic.ProtectedSharedLayers, len(payload))
	})
}

func TestLiveRetentionTemplateCreateDoesNotOverwrite(t *testing.T) {
	f := newV10Fixture(t, "arka-v10-test")
	ret := retention.NewService(f.store, f.store, f.store, f.kernel.ResolveBlobStore, nil)
	ret.SetLocker(f.store)
	server := httptest.NewServer(httpapi.NewServer(httpapi.ServerOptions{Kernel: f.kernel, Enterprise: f.store, Retention: ret}).Handler())
	t.Cleanup(server.Close)
	user, err := f.store.CreateUser(f.ctx, domain.User{ID: domain.NewUserID(), Username: "template-admin", Role: domain.RoleAdmin})
	mustV10(t, err)
	token, _, err := f.auth.IssueSessionToken(user)
	mustV10(t, err)
	admin := client.New(server.URL, token)
	repo, err := admin.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "template-test", Format: "raw", Type: "hosted"})
	mustV10(t, err)
	data := []byte("template fixture " + f.namespace)
	f.cleanupBlobs(t, data)
	mustV10(t, admin.UploadAsset(f.ctx, repo.Name, "archive/example.log", bytes.NewReader(data), "application/octet-stream"))

	ui := api.UpsertRetentionPolicyRequest{CreateOnly: true, Enabled: false, IncludeRegex: "^archive/.*[.]log$"}
	rule, err := admin.UpsertRepositoryRetention(f.ctx, repo.ID, ui)
	mustV10(t, err)
	if rule.Enabled || rule.IncludeRegex != ui.IncludeRegex {
		t.Fatalf("expected new disabled rule: %+v", rule)
	}
	_, err = admin.UpsertRepositoryRetention(f.ctx, repo.ID, api.UpsertRetentionPolicyRequest{
		CreateOnly: true, Enabled: true, IncludeRegex: ".*",
	})
	expectArkaStatus(t, err, http.StatusConflict)
	current, err := admin.GetRepositoryRetention(f.ctx, repo.ID)
	mustV10(t, err)
	if current.ID != rule.ID || current.Enabled || current.IncludeRegex != rule.IncludeRegex {
		t.Fatalf("existing rule has changed: %+v", current)
	}
	preview, err := admin.RunRepositoryRetention(f.ctx, repo.ID, api.RetentionRunRequest{DryRun: true})
	mustV10(t, err)
	if !preview.DryRun || preview.DeletedAssets != 1 {
		t.Fatalf("expected exactly one candidate in dry run: %+v", preview)
	}
	_, err = admin.RunRepositoryRetention(f.ctx, repo.ID, api.RetentionRunRequest{DryRun: false})
	if err == nil {
		t.Fatal("disabled policy unexpectedly executed")
	}
	mustV10(t, admin.DownloadAsset(f.ctx, repo.Name, "archive/example.log", io.Discard))
}
