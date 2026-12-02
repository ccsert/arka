package e2e

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/jobs"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func testNPMBuildPromotion(t *testing.T, f operationsFixture, k *core.Kernel, admin *client.Client) {
	t.Helper()
	const pkg = "@ci/build-artifact"
	ctx := f.ctx
	repo := func(name string) api.Repository {
		t.Helper()
		r, err := admin.CreateRepository(ctx, api.CreateRepositoryRequest{
			Name: name, Format: "npm", Type: "hosted", WritePolicy: "allow_once",
		})
		mustOperations(t, err)
		return r
	}
	dev, prod, empty := repo("npm-dev"), repo("npm-prod"), repo("npm-empty")

	publish := func(r api.Repository, version string, tags map[string]string, status int) []byte {
		t.Helper()
		manifest := fmt.Sprintf(`{"name":%q,"version":%q,"dependencies":{"left-pad":"^1.0.0"}}`, pkg, version)
		tgz := migrationTarGzip(t, "package/package.json", manifest)
		payload := struct {
			Name        string                     `json:"name"`
			Versions    map[string]json.RawMessage `json:"versions"`
			Tags        map[string]string          `json:"dist-tags"`
			Attachments map[string]struct {
				ContentType string `json:"content_type"`
				Data        string `json:"data"`
			} `json:"_attachments"`
		}{Name: pkg, Versions: map[string]json.RawMessage{version: json.RawMessage(manifest)}, Tags: tags}
		payload.Attachments = map[string]struct {
			ContentType string `json:"content_type"`
			Data        string `json:"data"`
		}{"build-artifact-" + version + ".tgz": {"application/gzip", base64.StdEncoding.EncodeToString(tgz)}}
		body, err := json.Marshal(payload)
		mustOperations(t, err)
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, admin.BaseURL+"/repository/"+r.Name+"/"+pkg, bytes.NewReader(body))
		mustOperations(t, err)
		req.Header.Set("Authorization", "Bearer "+admin.Token)
		req.Header.Set("Content-Type", "application/json")
		nexusDo(t, req, status)
		return tgz
	}
	publish(prod, "1.0.0", map[string]string{"latest": "1.0.0", "stable": "1.0.0"}, http.StatusOK)
	tgz := publish(dev, "2.0.0", map[string]string{"latest": "2.0.0"}, http.StatusOK)
	prod, err := admin.GetRepository(ctx, prod.ID)
	mustOperations(t, err)
	quota := prod.TotalBytes + int64(len(tgz))
	prod, err = admin.UpdateRepository(ctx, prod.ID, api.UpdateRepositoryRequest{QuotaBytes: &quota})
	mustOperations(t, err)

	type packument struct {
		Tags     map[string]string `json:"dist-tags"`
		Versions map[string]struct {
			Dependencies map[string]string `json:"dependencies"`
			Dist         struct {
				Tarball   string `json:"tarball"`
				Integrity string `json:"integrity"`
			} `json:"dist"`
		} `json:"versions"`
	}
	read := func(r api.Repository) packument {
		t.Helper()
		raw, _ := licenseDownload(t, admin, r.Name, pkg, http.StatusOK)
		var doc packument
		mustOperations(t, json.Unmarshal([]byte(raw), &doc))
		return doc
	}
	before := read(prod)
	if len(before.Versions) != 1 || before.Tags["stable"] != "1.0.0" {
		t.Fatalf("unexpected initial packument: %+v", before)
	}
	const tarball = pkg + "/-/build-artifact-2.0.0.tgz"
	b, err := admin.CreateBuild(ctx, api.CreateBuildRequest{Name: "npm-ci", Number: "2", Status: "success",
		Artifacts: []api.BuildArtifactReference{{RepositoryID: dev.ID, Path: tarball}}})
	mustOperations(t, err)
	defer func() { mustOperations(t, admin.DeleteBuild(ctx, b.ID)) }()
	for _, r := range []api.Repository{prod, empty} {
		out, err := admin.PromoteBuild(ctx, b.ID, api.PromoteBuildRequest{SourceRepositoryID: dev.ID, TargetRepositoryID: r.ID})
		mustOperations(t, err)
		if out.Status != "completed" || len(out.PromotedPaths) != 1 {
			t.Fatalf("npm promotion to %s: %+v", r.Name, out)
		}
	}

	worker := jobs.NewWorker(jobs.Options{Store: f.db, Repositories: k, PollInterval: 10 * time.Millisecond})
	worker.Start()
	defer func() { mustOperations(t, worker.Shutdown(ctx)) }()
	for _, r := range []api.Repository{prod, empty} {
		list, err := admin.ListJobs(ctx, &client.ListJobsParams{Kind: new("metadata_reindex"), RepoID: &r.ID})
		mustOperations(t, err)
		if list.Total != 1 {
			t.Fatalf("reindex job for %s: %+v", r.Name, list)
		}
		job := f.awaitJob(t, list.Items[0].ID, func(j api.AsyncJob) bool {
			return j.Status == "succeeded" || j.LastError != ""
		})
		if job.Status != "succeeded" {
			t.Fatalf("reindex job for %s failed: %s", r.Name, job.LastError)
		}
	}

	prod, err = admin.GetRepository(ctx, prod.ID)
	mustOperations(t, err)
	if prod.QuotaBytes != quota || prod.TotalBytes <= quota {
		t.Fatalf("the synthesized metadata must be accounted for at the original quota: used=%d quota=%d, wanted quota=%d",
			prod.TotalBytes, prod.QuotaBytes, quota)
	}
	publish(prod, "3.0.0", map[string]string{"latest": "3.0.0"}, http.StatusInsufficientStorage)
	merged := read(prod)
	if len(merged.Versions) != 2 || merged.Tags["latest"] != "1.0.0" || merged.Tags["stable"] != "1.0.0" ||
		merged.Versions["1.0.0"].Dist != before.Versions["1.0.0"].Dist {
		t.Fatalf("existing npm versions or tags changed: %+v", merged)
	}
	fresh := read(empty)
	if len(fresh.Versions) != 1 || fresh.Tags["latest"] != "2.0.0" {
		t.Fatalf("fresh npm packument: %+v", fresh)
	}
	for i, doc := range []packument{merged, fresh} {
		target := []api.Repository{prod, empty}[i]
		version := doc.Versions["2.0.0"]
		link, err := url.Parse(version.Dist.Tarball)
		mustOperations(t, err)
		prefix := "/repository/" + target.Name + "/"
		if link.Path != prefix+tarball || !strings.HasPrefix(version.Dist.Integrity, "sha512-") || version.Dependencies["left-pad"] != "^1.0.0" {
			t.Fatalf("invalid reconstructed tarball metadata: %+v", version)
		}
		body, _ := licenseDownload(t, admin, target.Name, strings.TrimPrefix(link.EscapedPath(), prefix), http.StatusOK)
		if !bytes.Equal([]byte(body), tgz) {
			t.Fatalf("native tarball download for %s returned different bytes", target.Name)
		}
	}
}
