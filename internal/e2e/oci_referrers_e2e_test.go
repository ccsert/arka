package e2e

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ccsert/arka/internal/config"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/formats/oci"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/retention"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestLivePostgresOCIReferrers(t *testing.T) {
	f := newOperationsFixture(t)
	f.kernel.Formats().MustRegister(oci.New())
	f.kernel.ConfigureStoredEgress(f.db)
	adminToken := f.auth.Token
	retentionAdmin, lookupErr := f.db.GetUserByUsername(f.ctx, "admin")
	mustOperations(t, lookupErr)
	const (
		image             = "team/app"
		manifestCT        = "application/vnd.oci.image.manifest.v1+json"
		indexCT           = "application/vnd.oci.image.index.v1+json"
		signatureType     = "application/vnd.dev.cosign.simplesigning.v1+json"
		sbomType          = "application/vnd.cyclonedx+json"
		indexArtifactType = "application/vnd.example.bundle.v1"
	)
	subjectDigest := "sha256:" + sha256Hex([]byte(ociTestManifest))
	legacySubject := "sha256:" + strings.Repeat("b", 64)
	emptySubject := "sha256:" + strings.Repeat("c", 64)
	subject := fmt.Sprintf(`{"mediaType":%q,"digest":%q,"size":%d}`, manifestCT, subjectDigest, len(ociTestManifest))
	configPayload, sbomPayload := `{}`, `{"bomFormat":"CycloneDX","specVersion":"1.6"}`
	configDigest := "sha256:" + sha256Hex([]byte(configPayload))
	sbomBlob := "sha256:" + sha256Hex([]byte(sbomPayload))
	signature := fmt.Sprintf(`{"schemaVersion":2,"mediaType":%q,"artifactType":%q,"subject":%s,"annotations":{"type":"signature"},"layers":[]}`, manifestCT, signatureType, subject)
	sbom := fmt.Sprintf(`{"schemaVersion":2,"mediaType":%q,"subject":%s,"config":{"mediaType":%q,"digest":%q,"size":%d},"layers":[{"mediaType":%q,"digest":%q,"size":%d}]}`,
		manifestCT, subject, sbomType, configDigest, len(configPayload), sbomType, sbomBlob, len(sbomPayload))
	indexManifest := fmt.Sprintf(`{"schemaVersion":2,"mediaType":%q,"artifactType":%q,"subject":%s,"manifests":[]}`, indexCT, indexArtifactType, subject)
	signatureDigest := "sha256:" + sha256Hex([]byte(signature))
	sbomDigest := "sha256:" + sha256Hex([]byte(sbom))
	indexDigest := "sha256:" + sha256Hex([]byte(indexManifest))
	indexJSON := func(digest, artifactType, origin string) string {
		return fmt.Sprintf(`{"schemaVersion":2,"mediaType":%q,"manifests":[{"mediaType":%q,"digest":%q,"size":%d,"artifactType":%q,"annotations":{"source":%q}}]}`,
			indexCT, manifestCT, digest, len(signature), artifactType, origin)
	}
	var upstreamRequests atomic.Int64
	upstreamQuery := make(chan string, 32)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamRequests.Add(1)
		switch r.URL.Path {
		case "/v2/" + image + "/referrers/" + subjectDigest:
			upstreamQuery <- r.URL.Query().Get("artifactType")
			w.Header().Set("Content-Type", indexCT)
			_, _ = io.WriteString(w, indexJSON(signatureDigest, signatureType, "proxy"))
		case "/v2/" + image + "/manifests/" + strings.Replace(legacySubject, ":", "-", 1):
			w.Header().Set("Content-Type", indexCT)
			_, _ = io.WriteString(w, indexJSON(sbomDigest, sbomType, "fallback"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)

	create := func(name, kind string, public bool, members ...string) api.Repository {
		t.Helper()
		in := api.CreateRepositoryRequest{Name: name, Format: "oci", Type: kind, AnonymousRead: public, MemberIDs: members}
		if kind == "proxy" {
			in.Upstream = &api.UpstreamConfigInput{URL: upstream.URL}
		}
		repo, err := f.auth.CreateRepository(f.ctx, in)
		mustOperations(t, err)
		return repo
	}
	public := create("refs-public", "hosted", true)
	private := create("refs-private", "hosted", false)
	proxy := create("refs-proxy", "proxy", false)
	group := create("refs-group", "group", true, private.ID, public.ID, proxy.ID)
	t.Setenv("ARKA_OCI_HOST_ROUTES", `[{"host":"referrers.example","readRepository":"refs-group","writeRepository":"refs-public"}]`)
	cfg, err := config.Load()
	mustOperations(t, err)
	server := httptest.NewServer(httpapi.NewServer(httpapi.ServerOptions{
		Kernel: f.kernel, DistributionHosts: cfg.DistributionHosts, Hardening: config.HTTPHardening{LoginRatePerMinute: 200},
	}).Handler())
	t.Cleanup(server.Close)
	direct := ociTestEndpoint{server: server}
	mapped := ociTestEndpoint{server: server, host: "referrers.example"}
	target := func(repo api.Repository) string { return "/v2/" + repo.Name + "/" + image }
	push := func(t *testing.T, repo api.Repository, ref, body, mediaType, wantSubject string) {
		t.Helper()
		sender := ociTestEndpoint{server: server, headers: http.Header{"Content-Type": {mediaType}}}
		headers, _ := sender.request(t, "PUT", target(repo)+"/manifests/"+ref, adminToken, body, 201)
		if got := headers.Get("OCI-Subject"); got != wantSubject {
			t.Fatalf("OCI-Subject = %q, want %q", got, wantSubject)
		}
	}
	type descriptor struct {
		Digest       string
		ArtifactType string
		MediaType    string
		Annotations  map[string]string
	}
	list := func(t *testing.T, endpoint ociTestEndpoint, path, credential, filter string, want ...string) []descriptor {
		t.Helper()
		if filter != "" {
			path += "?" + url.Values{"artifactType": {filter}}.Encode()
		}
		h, raw := endpoint.request(t, "GET", path, credential, "", 200)
		var doc struct {
			SchemaVersion int
			MediaType     string
			Manifests     []descriptor
		}
		mustOperations(t, json.Unmarshal(raw, &doc))
		got := make([]string, 0, len(doc.Manifests))
		for _, descriptor := range doc.Manifests {
			got = append(got, descriptor.Digest)
		}
		wantFilter := ""
		if filter != "" {
			wantFilter = "artifactType"
		}
		if h.Get("Content-Type") != indexCT || h.Get("OCI-Filters-Applied") != wantFilter || doc.SchemaVersion != 2 ||
			doc.MediaType != indexCT || doc.Manifests == nil || !slices.Equal(got, want) {
			t.Fatalf("%s: headers %v, index %s, want digests %v", path, h, raw, want)
		}
		return doc.Manifests
	}
	publicReferrers := target(public) + "/referrers/" + subjectDigest
	proxyReferrers := target(proxy) + "/referrers/"
	groupReferrers := target(group) + "/referrers/" + subjectDigest

	// Publish attachments first so retention can later distinguish them from
	// the latest tagged subject.
	push(t, public, "signature", signature, manifestCT, subjectDigest)
	push(t, public, signatureDigest, signature, manifestCT, subjectDigest)
	for digest, payload := range map[string]string{configDigest: configPayload, sbomBlob: sbomPayload} {
		direct.request(t, "POST", target(public)+"/blobs/uploads/?digest="+digest, adminToken, payload, 201)
	}
	push(t, public, "sbom", sbom, manifestCT, subjectDigest)
	push(t, public, "latest", ociTestManifest, manifestCT, "")
	push(t, private, indexDigest, indexManifest, indexCT, subjectDigest)

	t.Run("scoped manifest publisher can atomically index a subject", func(t *testing.T) {
		repo := create("refs-scoped-publish", "hosted", false)
		writer, err := f.auth.CreateUser(f.ctx, api.CreateUserRequest{
			Username: "refs-writer", Password: "refs-writer-password", Role: "member",
		})
		mustOperations(t, err)
		selector, err := f.auth.CreateContentSelector(f.ctx, api.ContentSelectorInput{
			Name: "refs-writer-" + repo.ID, Expression: `path =^ "/v2/team/app/manifests/"`,
		})
		mustOperations(t, err)
		_, err = f.auth.UpsertRepositoryGrant(f.ctx, repo.ID, api.UpsertGrantRequest{
			UserID: writer.ID, Permission: "write", SelectorID: selector.ID,
		})
		mustOperations(t, err)
		publisher := client.New(f.auth.BaseURL, "")
		login, err := publisher.Login(f.ctx, api.LoginRequest{Username: "refs-writer", Password: "refs-writer-password"})
		mustOperations(t, err)

		h, _ := direct.request(t, "PUT", target(repo)+"/manifests/latest", login.Token, ociTestManifest, 201)
		if h.Get("OCI-Subject") != "" {
			t.Fatal("ordinary manifest unexpectedly reports a subject")
		}
		h, _ = direct.request(t, "PUT", target(repo)+"/manifests/signature", login.Token, signature, 201)
		if h.Get("OCI-Subject") != subjectDigest {
			t.Fatalf("scoped publication lost OCI-Subject: %v", h)
		}
		direct.request(t, "PUT", "/v2/"+repo.Name+"/other/app/manifests/signature", login.Token, signature, 403)
		list(t, direct, target(repo)+"/referrers/"+subjectDigest, adminToken, signatureType, signatureDigest)
		badMediaType := strings.Replace(signature, `"subject":{"mediaType":"`+manifestCT+`"`, `"subject":{"mediaType":"invalid"`, 1)
		_, body := direct.request(t, "PUT", target(repo)+"/manifests/bad", login.Token, badMediaType, 400)
		if !strings.Contains(string(body), "MANIFEST_INVALID") {
			t.Fatalf("malformed subject mediaType: %s", body)
		}
	})

	t.Run("hosted subject indexing and OCI filter", func(t *testing.T) {
		ordered := []string{signatureDigest, sbomDigest}
		slices.Sort(ordered)
		list(t, direct, publicReferrers, adminToken, "", ordered...)
		signatures := list(t, direct, publicReferrers, adminToken, signatureType, signatureDigest)
		sboms := list(t, direct, publicReferrers, adminToken, sbomType, sbomDigest)
		if signatures[0].Annotations["type"] != "signature" || signatures[0].ArtifactType != signatureType || sboms[0].ArtifactType != sbomType {
			t.Fatalf("unexpected descriptors: %+v, %+v", signatures, sboms)
		}
		indexes := list(t, direct, target(private)+"/referrers/"+subjectDigest, adminToken, indexArtifactType, indexDigest)
		if indexes[0].MediaType != indexCT {
			t.Fatalf("unexpected image index descriptor: %+v", indexes[0])
		}
		list(t, direct, publicReferrers, adminToken, "application/vnd.unknown")
		list(t, direct, target(public)+"/referrers/"+emptySubject, adminToken, "")
		_, malformed := direct.request(t, "GET", target(public)+"/referrers/sha256:bad", adminToken, "", 400)
		if !strings.Contains(string(malformed), "DIGEST_INVALID") {
			t.Fatalf("malformed digest response: %s", malformed)
		}
		_, tags := direct.request(t, "GET", target(public)+"/tags/list", adminToken, "", 200)
		_, catalog := direct.request(t, "GET", "/v2/"+public.Name+"/_catalog", adminToken, "", 200)
		if strings.Contains(string(tags), "_referrers") || strings.Contains(string(catalog), "_referrers") {
			t.Fatalf("metadata leaked into tag/catalog listings: %s %s", tags, catalog)
		}
	})

	t.Run("management asset detail provides digest-pinned ORAS discovery", func(t *testing.T) {
		detail, err := f.auth.GetRepositoryAssetDetail(f.ctx, public.ID, &client.GetRepositoryAssetDetailParams{
			Path: "manifests/tags/" + image + "/latest",
		})
		mustOperations(t, err)
		if !slices.ContainsFunc(detail.UsageSnippets, func(snippet api.ClientSnippet) bool {
			return snippet.Title == "oras discover" && strings.Contains(snippet.Content, "/"+public.Name+"/"+image+"@"+subjectDigest)
		}) {
			t.Fatalf("asset detail lacks digest-pinned ORAS discovery: %+v", detail.UsageSnippets)
		}
	})

	t.Run("legacy Nexus and mapped bearer tokens", func(t *testing.T) {
		token := direct.token(t, "repository:"+public.Name+"/"+image+":pull", "")
		list(t, direct, publicReferrers, token, signatureType, signatureDigest)
		nexus := "/repository/" + public.Name + "/v2/" + image + "/referrers/" + subjectDigest
		list(t, direct, nexus, token, sbomType, sbomDigest)
		mappedToken := mapped.token(t, "repository:"+image+":pull", "")
		list(t, mapped, "/v2/"+image+"/referrers/"+subjectDigest, mappedToken, sbomType, sbomDigest)
		mapped.request(t, "GET", "/v2/other/app/referrers/"+subjectDigest, mappedToken, "", 401)
	})

	t.Run("group uses member order and authorization", func(t *testing.T) {
		ordered := []string{signatureDigest, sbomDigest}
		slices.Sort(ordered)
		got := list(t, direct, groupReferrers, adminToken, "", append([]string{indexDigest}, ordered...)...)
		for _, descriptor := range got {
			if descriptor.Digest == signatureDigest && descriptor.Annotations["source"] == "proxy" {
				t.Fatal("duplicate from a later proxy replaced the hosted descriptor")
			}
		}
		member, err := f.auth.CreateUser(f.ctx, api.CreateUserRequest{
			Username: "refs-reader", Password: "refs-reader-password", Role: "member",
		})
		mustOperations(t, err)
		// A selector grant on the private member permits discovery, but its
		// allowed image differs from the one holding the hidden attachment.
		selector, err := f.auth.CreateContentSelector(f.ctx, api.ContentSelectorInput{
			Name: "refs-other-image-" + private.ID, Expression: `path =~ ".*/other/app/.*"`,
		})
		mustOperations(t, err)
		_, err = f.auth.UpsertRepositoryGrant(f.ctx, private.ID, api.UpsertGrantRequest{
			UserID: member.ID, Permission: "read", SelectorID: selector.ID,
		})
		mustOperations(t, err)
		const credentials = "refs-reader:refs-reader-password"
		list(t, direct, groupReferrers, credentials, "", ordered...)
		_, err = f.auth.UpdateContentSelector(f.ctx, selector.ID, api.ContentSelectorInput{
			Name: selector.Name, Expression: `path =~ "/manifests/digests/team/app/.*"`,
		})
		mustOperations(t, err)
		list(t, direct, groupReferrers, credentials, "", append([]string{indexDigest}, ordered...)...)
	})

	t.Run("proxy forwards filter falls back on 404 and serves eligible offline cache", func(t *testing.T) {
		for len(upstreamQuery) > 0 {
			<-upstreamQuery
		}
		list(t, direct, proxyReferrers+subjectDigest, adminToken, signatureType, signatureDigest)
		select {
		case got := <-upstreamQuery:
			if got != signatureType {
				t.Fatalf("upstream artifactType = %q", got)
			}
		default:
			t.Fatal("filtered proxy request never reached upstream")
		}
		list(t, direct, proxyReferrers+subjectDigest, adminToken, sbomType)
		list(t, direct, proxyReferrers+legacySubject, adminToken, sbomType, sbomDigest)
		list(t, direct, proxyReferrers+emptySubject, adminToken, "")
		_, err := f.auth.UpdateRepository(f.ctx, proxy.ID, api.UpdateRepositoryRequest{
			ProxyPolicy: &api.ProxyPolicyPatch{OutboundBlocked: new(true)},
		})
		mustOperations(t, err)
		before := upstreamRequests.Load()
		list(t, direct, proxyReferrers+subjectDigest, adminToken, signatureType, signatureDigest)
		list(t, direct, proxyReferrers+legacySubject, adminToken, sbomType, sbomDigest)
		reader, err := f.auth.CreateUser(f.ctx, api.CreateUserRequest{
			Username: "refs-proxy-reader", Password: "refs-proxy-password", Role: "member",
		})
		mustOperations(t, err)
		selector, err := f.auth.CreateContentSelector(f.ctx, api.ContentSelectorInput{
			Name:       "refs-proxy-reader-" + proxy.ID,
			Expression: `path =^ "/v2/team/app/referrers/" || path =^ "/manifests/sha256/"`,
		})
		mustOperations(t, err)
		_, err = f.auth.UpsertRepositoryGrant(f.ctx, proxy.ID, api.UpsertGrantRequest{
			UserID: reader.ID, Permission: "read", SelectorID: selector.ID,
		})
		mustOperations(t, err)
		const readerCredentials = "refs-proxy-reader:refs-proxy-password"
		list(t, direct, proxyReferrers+subjectDigest, readerCredentials, signatureType, signatureDigest)
		legacyFiltered := proxyReferrers + legacySubject + "?artifactType=" + url.QueryEscape(sbomType)
		_, denied := direct.request(t, "GET", legacyFiltered, readerCredentials, "", 403)
		if strings.Contains(string(denied), sbomDigest) || strings.Contains(string(denied), `"source"`) {
			t.Fatalf("restricted cache hit leaked a descriptor: %s", denied)
		}
		list(t, direct, target(group)+"/referrers/"+legacySubject, readerCredentials, sbomType)
		if got := upstreamRequests.Load(); got != before {
			t.Fatalf("offline reads reached upstream: %d requests", got-before)
		}
		rule, err := f.auth.CreateRoutingRule(f.ctx, api.RoutingRuleInput{
			Name: "block-referrers-" + proxy.ID, Mode: "block", Matchers: []string{
				`.*/referrers/.*\?artifactType=application/vnd[.].*`,
				"/v2/" + image + "/manifests/" + strings.Replace(legacySubject, ":", "-", 1),
			},
		})
		mustOperations(t, err)
		_, err = f.auth.UpdateRepository(f.ctx, proxy.ID, api.UpdateRepositoryRequest{RoutingRuleID: &rule.ID})
		mustOperations(t, err)
		rawFilter := strings.Replace(url.QueryEscape(signatureType), "%2F", "/", 1)
		direct.request(t, "GET", proxyReferrers+subjectDigest+"?artifactType="+rawFilter, adminToken, "", 403)
		direct.request(t, "GET", legacyFiltered, adminToken, "", 403)
		if upstreamRequests.Load() != before {
			t.Fatal("warm fallback policy check reached upstream")
		}
		list(t, direct, proxyReferrers+subjectDigest, adminToken, signatureType, signatureDigest)
	})

	t.Run("retention keeps attachments their config and layers then digest deletion removes index", func(t *testing.T) {
		service := retention.NewService(f.db, f.db, f.db, f.kernel.ResolveBlobStore, nil)
		service.SetLocker(f.db)
		service.SetSemanticRuntime(f.kernel)
		_, err := f.auth.UpsertRepositoryRetention(f.ctx, public.ID, api.UpsertRetentionPolicyRequest{Enabled: true, KeepLastVersions: 1})
		mustOperations(t, err)
		repoID, err := domain.ParseRepoID(public.ID)
		mustOperations(t, err)
		actor := domain.Principal{Authenticated: true, Role: domain.RoleAdmin, UserID: retentionAdmin.ID}
		plan, err := service.Preview(f.ctx, actor, repoID, nil, nil)
		mustOperations(t, err)
		run, err := service.Execute(f.ctx, actor, repoID, plan.PlanID)
		mustOperations(t, err)
		if run.Semantic == nil || !slices.Contains(run.DeletedPaths, "manifests/tags/"+image+"/sbom") {
			t.Fatalf("expected the old SBOM tag to be pruned: %+v", run)
		}
		list(t, direct, publicReferrers, adminToken, sbomType, sbomDigest)
		direct.request(t, "GET", target(public)+"/manifests/"+sbomDigest, adminToken, "", 200)
		for _, digest := range []string{configDigest, sbomBlob} {
			direct.request(t, "GET", target(public)+"/blobs/"+digest, adminToken, "", 200)
		}
		direct.request(t, "DELETE", target(public)+"/manifests/"+sbomDigest, adminToken, "", 202)
		list(t, direct, publicReferrers, adminToken, "", signatureDigest)
		internal := "v2/" + image + "/_referrers/" + subjectDigest + "/" + sbomDigest + ".json"
		_, err = f.db.GetAssetByPath(f.ctx, repoID, internal)
		if !domain.IsCode(err, domain.ErrCodeNotFound) {
			t.Fatalf("deleted index entry still present in PostgreSQL: %v", err)
		}
	})

	t.Run("manifest-prefixed retention removes derived and orphaned index rows", func(t *testing.T) {
		repo := create("refs-retention-prefix", "hosted", true)
		repoID, err := domain.ParseRepoID(repo.ID)
		mustOperations(t, err)
		push(t, repo, "obsolete", signature, manifestCT, subjectDigest)
		push(t, repo, "orphan", sbom, manifestCT, subjectDigest)
		push(t, repo, "kept", `{"schemaVersion":2,"annotations":{"keep":"latest"}}`, manifestCT, "")
		indexPath := func(digest string) string {
			return "v2/" + image + "/_referrers/" + subjectDigest + "/" + digest + ".json"
		}
		obsolete, err := f.db.GetAssetByPath(f.ctx, repoID, indexPath(signatureDigest))
		mustOperations(t, err)
		orphan, err := f.db.GetAssetByPath(f.ctx, repoID, indexPath(sbomDigest))
		mustOperations(t, err)
		mustOperations(t, f.db.DeleteAssetByPath(f.ctx, repoID, "manifests/tags/"+image+"/orphan"))
		mustOperations(t, f.db.DeleteAssetByPath(f.ctx, repoID, "manifests/sha256/"+strings.TrimPrefix(sbomDigest, "sha256:")+"/tags/"+image))
		service := retention.NewService(f.db, f.db, f.db, f.kernel.ResolveBlobStore, nil)
		service.SetSemanticRuntime(f.kernel)
		_, err = f.auth.UpsertRepositoryRetention(f.ctx, repo.ID, api.UpsertRetentionPolicyRequest{
			Enabled: true, PathPrefix: "manifests/", KeepLastVersions: 1,
		})
		mustOperations(t, err)
		admin := domain.Principal{Authenticated: true, Role: domain.RoleAdmin, UserID: retentionAdmin.ID}
		result, err := service.Preview(f.ctx, admin, repoID, nil, nil)
		for _, dryRun := range []bool{true, false} {
			if !dryRun {
				result, err = service.Execute(f.ctx, admin, repoID, result.PlanID)
			}
			mustOperations(t, err)
			if !slices.Contains(result.DeletedPaths, obsolete.Path) || !slices.Contains(result.DeletedPaths, orphan.Path) {
				t.Fatalf("derived entries missing from dryRun=%t plan: %+v", dryRun, result)
			}
		}
		entries, err := f.db.ScanAssetsAfter(f.ctx, repoID, "v2/"+image+"/_referrers/", "", 10)
		mustOperations(t, err)
		if len(entries) != 0 {
			t.Fatalf("referrers rows remain after retention: %+v", entries)
		}
		direct.request(t, "GET", target(repo)+"/manifests/kept", adminToken, "", 200)
	})

	t.Run("referrers caps apply to hosted and group with live PostgreSQL", func(t *testing.T) {
		one := create("refs-size-one", "hosted", true)
		two := create("refs-size-two", "hosted", true)
		union := create("refs-size-group", "group", true, one.ID, two.ID)
		// HTML escaping in the JSON response expands each annotation to just
		// over 8 MiB while the original manifest stays small enough to push.
		large := strings.Repeat("<", (16<<20)/12+256)
		bigReferrer := func(id string) string {
			return fmt.Sprintf(`{"schemaVersion":2,"subject":%s,"annotations":{"id":%q,"padding":%q}}`, subject, id, large)
		}
		push(t, one, "one", bigReferrer("one"), manifestCT, subjectDigest)
		push(t, two, "two", bigReferrer("two"), manifestCT, subjectDigest)
		_, body := direct.request(t, "GET", target(union)+"/referrers/"+subjectDigest, adminToken, "", 413)
		if !strings.Contains(string(body), "MANIFEST_INVALID") || len(body) > 512 {
			t.Fatalf("group cap produced unexpected response: %q", body)
		}
		push(t, one, "three", bigReferrer("three"), manifestCT, subjectDigest)
		_, body = direct.request(t, "GET", target(one)+"/referrers/"+subjectDigest, "", "", 413)
		if !strings.Contains(string(body), "MANIFEST_INVALID") || len(body) > 512 {
			t.Fatalf("hosted cap produced unexpected response: %q", body)
		}
	})

}
