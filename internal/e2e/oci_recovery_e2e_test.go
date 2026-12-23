package e2e

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestLiveOCIRecovery(t *testing.T) {
	f, service, _, login := recoveryFixture(t)
	ctx := f.ctx
	admin := login("operator", domain.RoleAdmin)
	reader := login("reader", domain.RoleMember)
	setup := func(name string) api.Repository {
		repo, err := admin.CreateRepository(ctx, api.CreateRepositoryRequest{Name: name, Type: "hosted", Format: "oci", WritePolicy: "allow"})
		mustV10(t, err)
		policy, err := admin.UpsertRepositoryRetention(ctx, repo.ID, api.UpsertRetentionPolicyRequest{ManualOnly: true, Enabled: true, MinSizeBytes: 1})
		mustV10(t, err)
		if !policy.RecoverySupported {
			t.Fatal(policy)
		}
		_, err = admin.SetRecoveryDays(ctx, repo.ID, api.SetRecoveryDaysRequest{ExpectedUpdatedAt: policy.UpdatedAt, Days: 7})
		mustV10(t, err)
		return repo
	}
	const image = "team/app"
	const manifest = "application/vnd.oci.image.manifest.v1+json"
	const index = "application/vnd.oci.image.index.v1+json"
	call := func(repo api.Repository, method, path, media, body string, status int) string {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, admin.BaseURL+"/v2/"+repo.Name+"/"+image+"/"+path, strings.NewReader(body))
		mustV10(t, err)
		req.Header.Set("Authorization", "Bearer "+admin.Token)
		if media != "" {
			req.Header.Set("Content-Type", media)
		}
		resp, err := http.DefaultClient.Do(req)
		mustV10(t, err)
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		mustV10(t, err)
		if resp.StatusCode != status {
			t.Fatalf("%s %s: got %d want %d: %s", method, path, resp.StatusCode, status, data)
		}
		return string(data)
	}
	repo := setup("multiarch")
	peer := setup("shared")
	digest := func(body string) string { return "sha256:" + sha256Hex([]byte(body)) }
	blob := func(r api.Repository, body string) string {
		data := body + f.namespace
		call(r, "POST", "blobs/uploads/?digest="+digest(data), "application/octet-stream", data, 201)
		return digest(data)
	}
	put := func(name, media, body string) string {
		call(repo, "PUT", "manifests/"+name, media, body, 201)
		return digest(body)
	}
	shared := blob(repo, "shared")
	blob(peer, "shared")
	config := blob(repo, "config")
	var children []string
	for _, arch := range []string{"amd64", "arm64"} {
		data := fmt.Sprintf(`{"schemaVersion":2,"config":{"digest":%q},"layers":[{"digest":%q},{"digest":%q}]}`, config, shared, blob(repo, arch))
		child := put(digest(data), manifest, data)
		children = append(children, fmt.Sprintf(`{"digest":%q,"size":%d,"mediaType":%q,"platform":{"os":"linux","architecture":%q}}`, child, len(data), manifest, arch))
	}
	data := `{"schemaVersion":2,"manifests":[` + strings.Join(children, ",") + `]}`
	root := put("one", index, data)
	put("two", index, data)
	put("stable", index, data)
	attachment := fmt.Sprintf(`{"schemaVersion":2,"mediaType":%q,"artifactType":"application/example.signature","subject":{"digest":%q,"size":%d,"mediaType":%q},"layers":[{"digest":%q}]}`, manifest, root, len(data), index, blob(repo, "signature"))
	proof := put("attestation", manifest, attachment)
	impact, err := admin.GetAssetDeleteImpact(ctx, repo.ID, &client.GetAssetDeleteImpactParams{Subject: new(image), Name: new("one")})
	mustV10(t, err)
	graph := impact.Dependencies
	if impact.RecoveryDays != 7 || graph == nil || !graph.Complete || graph.Manifests != 4 || graph.Layers != 4 || graph.Blobs != 1 || graph.Referrers != 1 || graph.SharedBlobs != 1 || graph.SharedRepositories != 1 {
		t.Fatalf("impact %+v graph %+v", impact, graph)
	}
	params := &client.GetAssetDependenciesParams{Subject: image, Name: "one"}
	_, err = reader.GetAssetDependencies(ctx, repo.ID, params)
	expectArkaStatus(t, err, 403)
	details, err := admin.GetAssetDependencies(ctx, repo.ID, params)
	mustV10(t, err)
	for _, report := range []*api.ReferenceGraph{graph, &details} {
		top := report.Topology
		if top == nil || top.Truncated || top.Total != 10 || len(top.Items) != 10 || len(top.Links) != 11 {
			t.Fatalf("unexpected dependency topology %+v", top)
		}
		if top.Items[0].Label != image+":one" || top.Items[0].Digest != root || top.Items[1].Kind != "index" {
			t.Fatal(top)
		}
		counts := map[string]int{}
		for i, n := range top.Items {
			if n.Kind == "manifest" && (n.Label == "linux/amd64" || n.Label == "linux/arm64") {
				counts["platforms"]++
			}
			if n.Digest == proof && n.Kind == "attachment" && n.MediaType == "application/example.signature" {
				counts["attachments"]++
			}
			if n.Digest == shared && n.Kind == "layer" && n.SharedRepositories == 1 && n.SizeBytes != nil {
				for _, l := range top.Links {
					if l.Target == i && top.Items[l.Source].Kind == "manifest" {
						counts["shared"]++
					}
				}
			}
		}
		if counts["platforms"] != 2 || counts["attachments"] != 1 || counts["shared"] != 2 {
			t.Fatal(counts, top)
		}
	}
	del := api.DeleteRepositoryNamedReferencesRequest{Subject: image, RecoveryDays: 7, Items: []api.NamedReferenceVersion{{Name: "one", Digest: root}, {Name: "two", Digest: root}}}
	expectArkaStatus(t, reader.DeleteRepositoryNamedReferences(ctx, repo.ID, del), 403)
	del.RecoveryDays = 5
	expectArkaStatus(t, admin.DeleteRepositoryNamedReferences(ctx, repo.ID, del), 409)
	del.RecoveryDays = 7
	del.Items[1].Digest = proof
	expectArkaStatus(t, admin.DeleteRepositoryNamedReferences(ctx, repo.ID, del), 409)
	del.Items[1].Digest = root
	mustV10(t, admin.DeleteRepositoryNamedReferences(ctx, repo.ID, del))
	history, err := admin.ListRetentionHistory(ctx, repo.ID, nil)
	mustV10(t, err)
	if history.Total != 1 || !history.Items[0].NamedReferences || history.Items[0].Files != 2 || history.Items[0].ManualTarget != image {
		t.Fatal(history)
	}
	plan := history.Items[0].PlanID
	source, target := "tags", image
	matches, err := admin.ListRecoveryBatches(ctx, &client.ListRecoveryBatchesParams{Source: &source, Q: &target})
	mustV10(t, err)
	if matches.Total != 1 || matches.Items[0].PlanID != plan || matches.Items[0].Target != image || matches.Files != 2 {
		t.Fatal(matches)
	}
	preview := func(id string) api.RestoreSummary {
		summary, err := admin.RestoreRetention(ctx, repo.ID, id, api.RestoreRetentionRequest{Action: "preview"})
		mustV10(t, err)
		return summary
	}
	restore := func(id string) {
		summary := preview(id)
		if summary.Token == "" || summary.Dependencies == nil || !summary.Dependencies.Complete {
			t.Fatalf("preview %+v %+v", summary, summary.Dependencies)
		}
		res, err := admin.RestoreRetention(ctx, repo.ID, id, api.RestoreRetentionRequest{Action: "restore", Token: summary.Token})
		mustV10(t, err)
		if res.RestoredAt == nil {
			t.Fatal(res)
		}
	}
	get := func(path string, status int) string { return call(repo, "GET", path, "", "", status) }
	get("manifests/one", 404)
	get("manifests/two", 404)
	if get("manifests/stable", 200) != data {
		t.Fatal("unselected tag changed")
	}
	put("two", index, data)
	if check := preview(plan); check.Token != "" || check.Conflicts != 1 {
		t.Fatal(check)
	}
	get("manifests/one", 404)
	call(repo, "DELETE", "manifests/two", "", "", 202)
	// The last active tag disappears. A later retention run must preserve
	// the aliases, attachments and shared layers of the held batch.
	call(repo, "DELETE", "manifests/stable", "", "", 202)
	sweep := func() api.RetentionRunResult {
		p, err := admin.RunRepositoryRetention(ctx, repo.ID, api.RetentionRunRequest{DryRun: true})
		mustV10(t, err)
		if p.DeletedAssets == 0 {
			return p
		}
		live, err := admin.RunRepositoryRetention(ctx, repo.ID, api.RetentionRunRequest{PlanID: p.PlanID})
		mustV10(t, err)
		return live
	}
	if result := sweep(); result.DeletedAssets != 1 || !strings.HasSuffix(result.DeletedPaths[0], "/attestation") {
		t.Fatal(result)
	}
	if get("manifests/"+root, 200) != data || !strings.Contains(get("referrers/"+root, 200), proof) {
		t.Fatal("lost dependencies")
	}
	restore(plan)
	if get("manifests/one", 200) != data || get("manifests/two", 200) != data {
		t.Fatal("batch not restored")
	}
	// Use a separate repository to test a full semantic sweep with no
	// other roots, then prove cross-repository sharing cannot mask a lost path.
	repo = setup("whole-image")
	blob(repo, "shared")
	solo := blob(repo, "solo")
	leaf := fmt.Sprintf(`{"schemaVersion":2,"layers":[{"digest":%q},{"digest":%q}]}`, shared, solo)
	leafDigest := put("version", manifest, leaf)
	signed := fmt.Sprintf(`{"schemaVersion":2,"mediaType":%q,"artifactType":"application/example.signature","subject":{"digest":%q,"size":%d,"mediaType":%q},"layers":[{"digest":%q}]}`, manifest, leafDigest, len(leaf), manifest, solo)
	signedDigest := put("proof", manifest, signed)
	result := sweep()
	if result.DeletedAssets != 7 {
		t.Fatal(result)
	}
	get("manifests/version", 404)
	get("blobs/"+solo, 404)
	if call(peer, "GET", "blobs/"+shared, "", "", 200) != "shared"+f.namespace {
		t.Fatal("peer changed")
	}
	for i := 0; i < 2; i++ {
		_, err = service.RunBlobGC(ctx, domain.Principal{Authenticated: true, Role: domain.RoleAdmin}, false, 100)
		mustV10(t, err)
	}
	if strings.Contains(get("referrers/"+leafDigest, 200), signedDigest) {
		t.Fatal("deleted attachment still listed")
	}
	restore(result.PlanID)
	if !strings.Contains(get("referrers/"+leafDigest, 200), signedDigest) || get("manifests/proof", 200) != signed {
		t.Fatal("attachment missing after restore")
	}
	id, err := domain.ParseRepoID(repo.ID)
	mustV10(t, err)
	entry, err := f.store.GetAssetByPath(ctx, id, "v2/"+image+"/_referrers/"+leafDigest+"/"+signedDigest+".json")
	mustV10(t, err)
	if entry.ArtifactID != nil {
		t.Fatal("derived entry restored as standalone component")
	}
	if get("manifests/"+leafDigest, 200) != leaf || get("blobs/"+solo, 200) != "solo"+f.namespace {
		t.Fatal("pull after restore")
	}
	mustV10(t, admin.DeleteRepositoryNamedReferences(ctx, repo.ID, api.DeleteRepositoryNamedReferencesRequest{Subject: image, RecoveryDays: 7, Items: []api.NamedReferenceVersion{{Name: "version", Digest: leafDigest}}}))
	history, err = admin.ListRetentionHistory(ctx, repo.ID, nil)
	mustV10(t, err)
	mustV10(t, admin.DeleteRepositoryAsset(ctx, repo.ID, &client.DeleteRepositoryAssetParams{Path: "blobs/" + strings.TrimPrefix(shared, "sha256:")}))
	broken := preview(history.Items[0].PlanID)
	if broken.Token != "" || broken.Dependencies == nil || broken.Dependencies.Complete || broken.Dependencies.Missing != 1 || broken.Dependencies.FirstMissing != shared {
		t.Fatal(broken, broken.Dependencies)
	}
	missing := false
	if top := broken.Dependencies.Topology; top != nil {
		for _, n := range top.Items {
			if n.Digest == shared && n.Missing && n.SizeBytes == nil {
				missing = true
			}
		}
	}
	if !missing {
		t.Fatal("missing shared layer must remain visible in the restore graph")
	}
	get("manifests/version", 404)
}
