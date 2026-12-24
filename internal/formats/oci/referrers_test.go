package oci

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func TestHostedReferrersValidateAndTrackManifestLifecycle(t *testing.T) {
	d, rt := New(), &publicationRuntime{mockRuntime: newMockRuntime()}
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "hosted", Type: domain.RepoTypeHosted}
	const image = "team/referrers/app"
	subject := strings.Repeat("a", 64)
	endpoint := image + "/referrers/sha256:" + subject
	req := func(method, path, body string) *referrersTestResponse {
		w := serveTestV2(d, rt, repo, method, path, strings.NewReader(body))
		return &referrersTestResponse{status: w.Code, headers: w.Header(), body: w.Body.String()}
	}
	if _, coord, err := d.ParsePath("v2/" + endpoint); err != nil || coord == nil || coord.Name != image {
		t.Fatalf("referrers scope: %+v (%v)", coord, err)
	}
	bad := req("GET", image+"/referrers/sha512:"+subject, "")
	if bad.status != 400 || !strings.Contains(bad.body, "DIGEST_INVALID") {
		t.Fatalf("invalid digest: %+v", bad)
	}
	empty := req("GET", endpoint, "")
	if empty.status != 200 || empty.body != "{\"schemaVersion\":2,\"mediaType\":\""+indexContentType+"\",\"manifests\":[]}\n" {
		t.Fatalf("empty OCI index: %+v", empty)
	}
	for _, descriptor := range []string{
		`null`, `[]`, `{"digest":"sha256:short","mediaType":"example","size":0}`,
		fmt.Sprintf(`{"digest":"sha256:%s","size":0}`, subject),
		fmt.Sprintf(`{"digest":"sha256:%s","mediaType":"example"}`, subject),
		fmt.Sprintf(`{"digest":"sha256:%s","mediaType":"application/example","size":-1}`, subject),
		fmt.Sprintf(`{"digest":"sha256:%s","mediaType":"invalid","size":0}`, subject),
		fmt.Sprintf(`{"digest":"sha256:%s","mediaType":"","size":0}`, subject),
		fmt.Sprintf(`{"digest":"sha256:%s","mediaType":"application/*","size":0}`, subject),
		fmt.Sprintf(`{"digest":"sha256:%s","mediaType":%q,"size":0}`, subject, "application/%json"),
		fmt.Sprintf(`{"digest":"sha256:%s","mediaType":%q,"size":0}`, subject, "application/\u212ajson"),
	} {
		got := req("PUT", image+"/manifests/bad", `{"schemaVersion":2,"subject":`+descriptor+`}`)
		if got.status != 400 || !strings.Contains(got.body, "MANIFEST_INVALID") || len(rt.assets[repo.ID]) != 0 {
			t.Fatalf("invalid subject %s: %+v", descriptor, got)
		}
	}
	ref := fmt.Sprintf(`{"schemaVersion":2,"subject":{"mediaType":%q,"digest":"sha256:%s","size":0},"artifactType":"application/example","annotations":{"example.key":"value"}}`, defaultManifestContentType, subject)
	refDigest := sha256Hex([]byte(ref))
	put := req("PUT", image+"/manifests/latest", ref)
	if put.status != 201 || put.headers.Get("OCI-Subject") != "sha256:"+subject {
		t.Fatalf("publish before subject: %+v", put)
	}
	filtered := req("GET", endpoint+"?artifactType=application%2Fexample", "")
	var index referrersIndex
	if err := json.Unmarshal([]byte(filtered.body), &index); err != nil || filtered.status != 200 ||
		filtered.headers.Get("OCI-Filters-Applied") != "artifactType" || len(index.Manifests) != 1 ||
		index.Manifests[0].Annotations["example.key"] != "value" || index.Manifests[0].Size != int64(len(ref)) {
		t.Fatalf("filtered descriptor: %+v, %v", filtered, err)
	}
	// Independent image references to identical bytes keep independent entries.
	if got := req("PUT", "other/app/manifests/latest", ref); got.status != 201 {
		t.Fatalf("publish second image: %+v", got)
	}
	rt.failPath = referrerKey(image, subject, refDigest)
	if got := req("DELETE", image+"/manifests/sha256:"+refDigest, ""); got.status != 403 {
		t.Fatalf("expected the index write failure to abort manifest deletion: %+v", got)
	}
	if got := req("GET", endpoint, ""); !strings.Contains(got.body, refDigest) {
		t.Fatalf("rolled-back deletion lost the manifest or index: %+v", got)
	}
	rt.failPath = ""
	if got := req("DELETE", image+"/manifests/sha256:"+refDigest, ""); got.status != 202 {
		t.Fatalf("delete digest: %+v", got)
	}
	if _, _, err := rt.GetAsset(t.Context(), repo, referrerKey(image, subject, refDigest)); !domain.IsCode(err, domain.ErrCodeNotFound) {
		t.Fatalf("referrer index entry remains: %v", err)
	}
	if got := req("GET", endpoint, ""); got.body != empty.body {
		t.Fatalf("deleted referrer listed: %+v", got)
	}
	if got := req("GET", "other/app/referrers/sha256:"+subject, ""); !strings.Contains(got.body, refDigest) {
		t.Fatalf("second image lost its referrer: %+v", got)
	}
	// A manifest removed by a separate catalog operation can leave an index row.
	if err := rt.mockRuntime.DeleteAsset(t.Context(), repo, tagAliasPath("other/app", refDigest)); err != nil {
		t.Fatal(err)
	}
	if got := req("GET", "other/app/referrers/sha256:"+subject, ""); got.body != empty.body {
		t.Fatalf("stale descriptor was visible: %+v", got)
	}
}

type referrersTestResponse struct {
	status  int
	headers http.Header
	body    string
}

func TestProxyReferrersPaginationAndFallback(t *testing.T) {
	rt := newMockRuntime()
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "proxy", Type: domain.RepoTypeProxy}
	subject := strings.Repeat("a", 64)
	endpoint := "v2/team/app/referrers/sha256:" + subject
	const query = "?artifactType=application%2Fexample"
	result := func(digest string) string {
		return fmt.Sprintf(`{"schemaVersion":2,"mediaType":%q,"manifests":[{"mediaType":%q,"digest":"sha256:%s","size":1,"artifactType":"application/example"}]}`, indexContentType, defaultManifestContentType, digest)
	}
	withBody := func(status int, content string, headers http.Header) func() (*spi.UpstreamResponse, error) {
		return func() (*spi.UpstreamResponse, error) {
			return &spi.UpstreamResponse{StatusCode: status, ContentType: indexContentType, Header: headers, Body: io.NopCloser(strings.NewReader(content))}, nil
		}
	}
	rt.upstream[endpoint+query] = withBody(200, result(strings.Repeat("b", 64)), http.Header{"Link": {`<?last=2>; rel="next"`}})
	rt.upstream[endpoint+query+"&last=2"] = withBody(200, result(strings.Repeat("c", 64)), nil)
	got, err := fetchReferrers(t.Context(), rt, repo, endpoint, endpoint+query, "team/app", subject, "application/example")
	if err != nil || len(got.Manifests) != 2 || got.FallbackTagPath == nil || *got.FallbackTagPath != "" {
		t.Fatalf("pagination: %+v (%v)", got, err)
	}
	rt.upstream[endpoint+query] = withBody(200, result(strings.Repeat("b", 64)), http.Header{"Link": {`<https://wrong.example/referrers?last=2>; rel="next"`}})
	if _, err := fetchReferrers(t.Context(), rt, repo, endpoint, endpoint+query, "team/app", subject, "application/example"); err == nil {
		t.Fatal("accepted continuation outside the upstream endpoint")
	}
	fallback := "v2/team/app/manifests/sha256-" + subject
	rt.upstream[fallback] = withBody(200, result(strings.Repeat("c", 64)), nil)
	got, err = fetchReferrers(t.Context(), rt, repo, endpoint, endpoint, "team/app", subject, "")
	if err != nil || len(got.Manifests) != 1 || got.FallbackTagPath == nil || *got.FallbackTagPath != fallback {
		t.Fatalf("fallback: %+v (%v)", got, err)
	}
	rt.upstream[endpoint] = withBody(403, "", nil)
	if _, err := fetchReferrers(t.Context(), rt, repo, endpoint, endpoint, "team/app", subject, ""); err == nil {
		t.Fatal("fallback concealed an upstream authorization error")
	}
}

func TestRetentionKeepsReferrerWithRetainedImageWhenOtherImageUsesTheSameDigest(t *testing.T) {
	rt := newMockRuntime()
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "hosted", Type: domain.RepoTypeHosted}
	const image = "team/app"
	subject := `{"schemaVersion":2,"annotations":{"subject":"kept"}}`
	subjectDigest := sha256Hex([]byte(subject))
	config, layer := "attached config", "attached layer"
	configDigest, layerDigest := sha256Hex([]byte(config)), sha256Hex([]byte(layer))
	referrer := fmt.Sprintf(`{"schemaVersion":2,"subject":{"mediaType":%q,"digest":"sha256:%s","size":%d},"config":{"digest":"sha256:%s"},"layers":[{"digest":"sha256:%s"}]}`, defaultManifestContentType, subjectDigest, len(subject), configDigest, layerDigest)
	refDigest := sha256Hex([]byte(referrer))
	for _, spec := range []struct{ image, tag, body string }{
		{image, "attachment", referrer},
		{"other/app", "attachment", referrer},
		{image, "kept", subject},
	} {
		w := serveTestV2(New(), rt, repo, "PUT", spec.image+"/manifests/"+spec.tag, strings.NewReader(spec.body))
		if w.Code != 201 {
			t.Fatalf("PUT %s: %d %s", spec.tag, w.Code, w.Body)
		}
	}
	if err := rt.DeleteAsset(t.Context(), repo, tagManifestPrefix+"other/app/attachment"); err != nil {
		t.Fatal(err)
	}
	kept := rt.assets[repo.ID][tagManifestPrefix+image+"/kept"]
	kept.asset.UpdatedAt = time.Now()
	rt.assets[repo.ID][kept.asset.Path] = kept
	for digest, body := range map[string]string{configDigest: config, layerDigest: layer} {
		if _, err := New().ImportAsset(t.Context(), rt, repo, "v2/"+image+"/blobs/sha256:"+digest, "", strings.NewReader(body), digest); err != nil {
			t.Fatal(err)
		}
	}
	assets, err := rt.ListAssets(t.Context(), repo.ID, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := New().PlanRetention(t.Context(), spi.RetentionInput{
		Repository: repo, Assets: assets, KeepLastVersions: 1,
		Eligible: func(a domain.Asset) bool { return true },
		Open: func(ctx context.Context, a domain.Asset) (io.ReadCloser, error) {
			_, body, err := rt.GetAsset(ctx, repo, a.Path)
			return body, err
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	swept := make(map[string]bool)
	for _, asset := range plan.Delete {
		swept[asset.Path] = true
		switch asset.Path {
		case tagAliasPath(image, refDigest), referrerKey(image, subjectDigest, refDigest), "blobs/" + configDigest, "blobs/" + layerDigest:
			t.Fatalf("retention would remove attached data: %s", asset.Path)
		}
	}
	if !swept[tagAliasPath("other/app", refDigest)] || !swept[referrerKey("other/app", subjectDigest, refDigest)] {
		t.Fatalf("retention kept the unrelated orphan alias or index: %v", swept)
	}
}

func TestHostedReferrersIncludesPreUpgradeTagEntriesWithValidSubject(t *testing.T) {
	rt := newMockRuntime()
	d := New()
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "hosted", Type: domain.RepoTypeHosted}
	const image = "team/app"
	subject := strings.Repeat("a", 64)
	ref := fmt.Sprintf(`{"schemaVersion":2,"subject":{"mediaType":%q,"digest":"sha256:%s","size":0},"artifactType":"application/example","annotations":{"actual":"annotation"}}`, defaultManifestContentType, subject)
	digest := sha256Hex([]byte(ref))
	unrelated := `{"schemaVersion":2}`
	importManifest := func(tag, data, contentType string) {
		t.Helper()
		if _, err := d.ImportAsset(t.Context(), rt, repo, "v2/"+image+"/manifests/"+tag, contentType, strings.NewReader(data), sha256Hex([]byte(data))); err != nil {
			t.Fatal(err)
		}
	}
	importManifest("attachment", ref, defaultManifestContentType)
	if err := rt.DeleteAsset(t.Context(), repo, referrerKey(image, subject, digest)); err != nil {
		t.Fatal(err)
	}
	importManifest("unrelated", unrelated, defaultManifestContentType)
	legacy := fmt.Sprintf(`{"schemaVersion":2,"mediaType":%q,"manifests":[{"mediaType":%q,"digest":"sha256:%s","size":%d},{"mediaType":%q,"digest":"sha256:%s","size":%d}]}`,
		indexContentType, defaultManifestContentType, digest, len(ref), defaultManifestContentType, sha256Hex([]byte(unrelated)), len(unrelated))
	importManifest(referrersTag(subject), legacy, indexContentType)
	w := serveTestV2(d, rt, repo, "GET", image+"/referrers/sha256:"+subject, nil)
	var index referrersIndex
	err := json.Unmarshal(w.Body.Bytes(), &index)
	if w.Code != 200 || err != nil || len(index.Manifests) != 1 || index.Manifests[0].Digest != "sha256:"+digest ||
		index.Manifests[0].ArtifactType != "application/example" || index.Manifests[0].Annotations["actual"] != "annotation" {
		t.Fatalf("pre-upgrade referrers: %d %s (%v)", w.Code, w.Body, err)
	}
}

func TestDescribeReferrerMediaTypes(t *testing.T) {
	digest := strings.Repeat("a", 64)
	for _, tc := range []struct{ mediaType, wantArtifactType string }{
		{indexContentType, ""},
		{dockerManifestContentType, "application/vnd.example.config"},
	} {
		raw := fmt.Sprintf(`{"schemaVersion":2,"mediaType":%q,"subject":{"mediaType":%q,"digest":"sha256:%s","size":0},"config":{"mediaType":"application/vnd.example.config"}}`,
			tc.mediaType, defaultManifestContentType, digest)
		subject, descriptor, err := describeReferrer([]byte(raw), tc.mediaType, sha256Hex([]byte(raw)))
		if err != nil || subject != digest || descriptor.MediaType != tc.mediaType || descriptor.ArtifactType != tc.wantArtifactType {
			t.Errorf("%s: subject %q, descriptor %+v, error %v", tc.mediaType, subject, descriptor, err)
		}
	}
}

func TestReferrersAggregateLimitsHostedAndGroup(t *testing.T) {
	const image = "team/app"
	subject := strings.Repeat("a", 64)
	for _, tc := range []struct {
		name    string
		members int
		count   int
		padding string
	}{
		{name: "hosted count", members: 1, count: maxReferrerDescriptors + 1},
		{name: "group count", members: 2, count: maxReferrerDescriptors + 1},
		{name: "hosted bytes", members: 1, count: 2, padding: strings.Repeat("<", maxManifestBytes/12+256)},
		{name: "group bytes", members: 2, count: 2, padding: strings.Repeat("<", maxManifestBytes/12+256)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := newMockRuntime()
			members := make([]domain.Repository, tc.members)
			for i := range members {
				members[i] = domain.Repository{ID: domain.NewRepoID(), Name: fmt.Sprintf("hosted-%d", i), Type: domain.RepoTypeHosted}
				rt.assets[members[i].ID] = make(map[string]storedObject)
			}
			for i := 0; i < tc.count; i++ {
				digest := fmt.Sprintf("%064x", i)
				repo := members[i%len(members)]
				key := referrerKey(image, subject, digest)
				raw := fmt.Appendf(nil, `{"mediaType":%q,"digest":"sha256:%s","size":2,"annotations":{"padding":%q}}`, defaultManifestContentType, digest, tc.padding)
				rt.assets[repo.ID][key] = storedObject{asset: domain.Asset{Path: key}, data: raw}
				alias := tagAliasPath(image, digest)
				rt.assets[repo.ID][alias] = storedObject{asset: domain.Asset{Path: alias, SHA256: digest, SizeBytes: 2}}
			}
			repo := members[0]
			if len(members) > 1 {
				repo = domain.Repository{ID: domain.NewRepoID(), Name: "group", Type: domain.RepoTypeGroup}
				rt.groupMap[repo.ID] = members
			}
			path := image + "/referrers/sha256:" + subject
			w := serveTestV2(New(), rt, repo, "GET", path, nil)
			if w.Code != http.StatusRequestEntityTooLarge || !strings.Contains(w.Body.String(), "MANIFEST_INVALID") || w.Body.Len() > 512 {
				t.Fatalf("expected bounded OCI error, got status %d (%d bytes)", w.Code, w.Body.Len())
			}
		})
	}
}

func TestProxyReferrersLimitsReturnOCI413(t *testing.T) {
	const image = "team/app"
	subject := strings.Repeat("a", 64)
	requestPath := image + "/referrers/sha256:" + subject
	endpoint := "v2/" + requestPath
	item := fmt.Sprintf(`{"mediaType":%q,"digest":"sha256:%s","size":0}`, defaultManifestContentType, strings.Repeat("b", 64))
	empty := fmt.Sprintf(`{"schemaVersion":2,"mediaType":%q,"manifests":[]}`, indexContentType)
	oversized := fmt.Sprintf(`{"schemaVersion":2,"mediaType":%q,"manifests":[%s%s]}`, indexContentType, strings.Repeat(item+",", maxReferrerDescriptors), item)
	padding := strings.Repeat(" ", maxManifestBytes/2)
	for _, tc := range []struct {
		name, body, next string
	}{
		{name: "descriptor count", body: oversized},
		{name: "single page bytes", body: empty + padding + padding},
		{name: "cumulative page bytes", body: empty + padding, next: empty + padding},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := newMockRuntime()
			proxy := domain.Repository{ID: domain.NewRepoID(), Name: "proxy", Type: domain.RepoTypeProxy}
			group := domain.Repository{ID: domain.NewRepoID(), Name: "group", Type: domain.RepoTypeGroup}
			rt.groupMap[group.ID] = []domain.Repository{proxy}
			var headers http.Header
			if tc.next != "" {
				headers = http.Header{"Link": {`<?last=2>; rel="next"`}}
				rt.upstream[endpoint+"?last=2"] = func() (*spi.UpstreamResponse, error) {
					return &spi.UpstreamResponse{StatusCode: 200, ContentType: indexContentType, Body: io.NopCloser(strings.NewReader(tc.next))}, nil
				}
			}
			rt.upstream[endpoint] = func() (*spi.UpstreamResponse, error) {
				return &spi.UpstreamResponse{StatusCode: 200, ContentType: indexContentType, Header: headers, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			}
			for _, repo := range []domain.Repository{proxy, group} {
				w := serveTestV2(New(), rt, repo, "GET", requestPath, nil)
				if w.Code != http.StatusRequestEntityTooLarge || !strings.Contains(w.Body.String(), "MANIFEST_INVALID") {
					t.Fatalf("%s: expected OCI 413, got %d %s", repo.Name, w.Code, w.Body)
				}
				if len(rt.assets[proxy.ID]) != 0 {
					t.Fatal("oversized index was cached")
				}
			}
		})
	}
}

func TestOCIGroupReferrersIsolatesFailingProxiesAndPreservesHealthyMembers(t *testing.T) {
	d := New()
	const image = "team/app"
	subject := strings.Repeat("a", 64)
	hostedRef := fmt.Sprintf(`{"schemaVersion":2,"subject":{"mediaType":%q,"digest":"sha256:%s","size":0},"artifactType":"application/vnd.example.hosted"}`, defaultManifestContentType, subject)
	hostedDigest := sha256Hex([]byte(hostedRef))
	proxyDigest := strings.Repeat("d", 64)
	proxyBody := fmt.Sprintf(`{"schemaVersion":2,"mediaType":%q,"manifests":[{"mediaType":%q,"digest":"sha256:%s","size":12,"artifactType":"application/vnd.example.proxy"}]}`, indexContentType, defaultManifestContentType, proxyDigest)

	hosted := domain.Repository{ID: domain.NewRepoID(), Name: "docker-hosted", Type: domain.RepoTypeHosted}
	brokenProxy := domain.Repository{ID: domain.NewRepoID(), Name: "gcr-proxy", Type: domain.RepoTypeProxy}
	healthyProxy := domain.Repository{ID: domain.NewRepoID(), Name: "quay-proxy", Type: domain.RepoTypeProxy}
	group := domain.Repository{ID: domain.NewRepoID(), Name: "docker-group", Type: domain.RepoTypeGroup}

	var mu sync.Mutex
	inFlight := 0
	maxInFlight := 0

	rt := &perRepoUpstreamRuntime{
		mockRuntime: newMockRuntime(),
		byRepo: map[domain.RepoID]func(context.Context, string) (*spi.UpstreamResponse, error){
			brokenProxy.ID: func(_ context.Context, _ string) (*spi.UpstreamResponse, error) {
				mu.Lock()
				inFlight++
				if inFlight > maxInFlight {
					maxInFlight = inFlight
				}
				mu.Unlock()
				time.Sleep(40 * time.Millisecond)
				mu.Lock()
				inFlight--
				mu.Unlock()
				return nil, domain.UpstreamError("dial tcp timeout", context.DeadlineExceeded)
			},
			healthyProxy.ID: func(_ context.Context, _ string) (*spi.UpstreamResponse, error) {
				mu.Lock()
				inFlight++
				if inFlight > maxInFlight {
					maxInFlight = inFlight
				}
				mu.Unlock()
				time.Sleep(40 * time.Millisecond)
				mu.Lock()
				inFlight--
				mu.Unlock()
				return &spi.UpstreamResponse{
					StatusCode:  http.StatusOK,
					ContentType: indexContentType,
					URL:         "https://quay.invalid/v2/" + image + "/referrers/sha256:" + subject,
					Body:        io.NopCloser(strings.NewReader(proxyBody)),
				}, nil
			},
		},
	}
	rt.groupMap[group.ID] = []domain.Repository{hosted, brokenProxy, healthyProxy}
	if put := serveTestV2(d, rt, hosted, http.MethodPut, image+"/manifests/att", strings.NewReader(hostedRef)); put.Code != http.StatusCreated {
		t.Fatalf("seed hosted referrer: %d %s", put.Code, put.Body)
	}

	w := serveTestV2(d, rt, group, http.MethodGet, image+"/referrers/sha256:"+subject, nil)
	var idx referrersIndex
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &idx) != nil || len(idx.Manifests) != 2 {
		t.Fatalf("group referrers with one failing proxy: status %d body=%s", w.Code, w.Body.String())
	}
	if idx.Manifests[0].Digest != "sha256:"+hostedDigest || idx.Manifests[1].Digest != "sha256:"+proxyDigest {
		t.Fatalf("unexpected group referrers order/digests: %+v", idx.Manifests)
	}
	if maxInFlight < 2 {
		t.Fatalf("expected concurrent group proxy referrers fan-out, maxInFlight=%d", maxInFlight)
	}

	// Proxy-only group where every member fails and nothing is cached must still fail closed with 502.
	allBroken := domain.Repository{ID: domain.NewRepoID(), Name: "all-broken", Type: domain.RepoTypeGroup}
	rt.groupMap[allBroken.ID] = []domain.Repository{brokenProxy}
	w = serveTestV2(d, rt, allBroken, http.MethodGet, image+"/referrers/sha256:"+subject, nil)
	if w.Code != http.StatusBadGateway {
		t.Fatalf("all-broken referrers group: status %d, want 502: %s", w.Code, w.Body.String())
	}
}
