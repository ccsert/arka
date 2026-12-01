package e2e

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/config"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/formats/oci"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/pkg/api"
)

const ociTestManifest = `{"schemaVersion":2,"layers":[]}`

type ociTestEndpoint struct {
	server  *httptest.Server
	host    string
	headers http.Header
}

func (e ociTestEndpoint) request(t *testing.T, method, path, credential, body string, status int) (http.Header, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, e.server.URL+path, strings.NewReader(body))
	mustOperations(t, err)
	if e.host != "" {
		req.Host = e.host
	}
	for name, values := range e.headers {
		req.Header[name] = values
	}
	if credential != "" {
		if user, pass, basic := strings.Cut(credential, ":"); basic {
			req.SetBasicAuth(user, pass)
		} else {
			req.Header.Set("Authorization", "Bearer "+credential)
		}
	}
	res, err := e.server.Client().Do(req)
	mustOperations(t, err)
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	mustOperations(t, err)
	if res.StatusCode != status {
		t.Fatalf("%s %s (%s): got %d, want %d: %s", method, path, e.host, res.StatusCode, status, data)
	}
	return res.Header, data
}

func ociTokenPath(scope string) string {
	return "/v2/token?" + url.Values{"service": {"arka"}, "scope": {scope}}.Encode()
}

func (e ociTestEndpoint) token(t *testing.T, scope, credential string) string {
	t.Helper()
	headers, body := e.request(t, http.MethodGet, ociTokenPath(scope), credential, "", http.StatusOK)
	var payload struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
		IssuedAt    string `json:"issued_at"`
	}
	mustOperations(t, json.Unmarshal(body, &payload))
	_, err := time.Parse(time.RFC3339, payload.IssuedAt)
	if err != nil || payload.Token == "" || payload.Token != payload.AccessToken || payload.ExpiresIn < 60 ||
		headers.Get("Cache-Control") != "no-store" {
		t.Fatalf("invalid Distribution token response: expiresIn=%d issuedAt=%q headers=%v", payload.ExpiresIn, payload.IssuedAt, headers)
	}
	return payload.Token
}

func TestLivePostgresOCIDistribution(t *testing.T) {
	f := newOperationsFixture(t)
	f.kernel.Formats().MustRegister(oci.New())
	f.kernel.ConfigureStoredEgress(f.db)
	const image = "team/blobs/uploads/app"
	const privateImage = "team/secret"
	blob := "upstream layer data"
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(blob)))
	var upstreamRequests atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamRequests.Add(1)
		switch r.URL.Path {
		case "/v2/" + image + "/manifests/latest":
			w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
			_, _ = io.WriteString(w, ociTestManifest)
		case "/v2/" + image + "/tags/list":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"tags":["visible","middle-hidden","hidden"]}`)
		case "/v2/" + image + "/manifests/visible":
			w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
			_, _ = io.WriteString(w, ociTestManifest)
		case "/v2/" + image + "/manifests/oversized":
			w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			_, _ = io.WriteString(w, strings.Repeat("x", (16<<20)+1))
		case "/v2/" + image + "/blobs/" + digest:
			_, _ = io.WriteString(w, blob)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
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
	hosted := create("oci-public", "hosted", true)
	private := create("oci-private", "hosted", false)
	proxy := create("oci-proxy", "proxy", true)
	group := create("oci-group", "group", true, private.ID, hosted.ID, proxy.ID)
	create("oci-read-only", "group", true, hosted.ID)
	raw, err := f.auth.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "test-raw", Type: "hosted", Format: "raw", AnonymousRead: true})
	mustOperations(t, err)

	t.Setenv("ARKA_OCI_HOST_ROUTES", `[
		{"host":"registry.example","readRepository":"oci-group","writeRepository":"oci-public"},
		{"host":"alias.example","readRepository":"oci-group","writeRepository":"oci-public"},
		{"host":"private.example","readRepository":"oci-private"},
		{"host":"read-only.example","readRepository":"oci-read-only"},
		{"host":"broken.example","readRepository":"oci-group","writeRepository":"test-raw"}
	]`)
	cfg, err := config.Load()
	mustOperations(t, err)
	opts := httpapi.ServerOptions{Kernel: f.kernel, DistributionHosts: cfg.DistributionHosts, Hardening: config.HTTPHardening{LoginRatePerMinute: 200}}
	direct := httptest.NewServer(httpapi.NewServer(opts).Handler())
	defer direct.Close()
	opts.Hardening.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}
	trusted := httptest.NewServer(httpapi.NewServer(opts).Handler())
	defer trusted.Close()

	legacy := ociTestEndpoint{server: direct}
	mapped := ociTestEndpoint{server: direct, host: "REGISTRY.EXAMPLE:5443"}
	const mappedOrigin = "http://registry.example:5443"
	const basic = "admin:operations-test-password"
	legacy.request(t, "PUT", "/v2/"+hosted.Name+"/"+image+"/manifests/latest", basic, ociTestManifest, 201)
	legacy.request(t, "PUT", "/v2/"+private.Name+"/"+privateImage+"/manifests/latest", basic, ociTestManifest, 201)
	privateBlob := "private layer data"
	privateDigest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(privateBlob)))
	legacy.request(t, "POST", "/v2/"+private.Name+"/"+privateImage+"/blobs/uploads/?digest="+privateDigest, basic, privateBlob, 201)

	t.Run("anonymous pulls via legacy hosted proxy and group", func(t *testing.T) {
		h, _ := legacy.request(t, "GET", "/v2/", "", "", 401)
		if got := h.Get("WWW-Authenticate"); got != fmt.Sprintf(`Bearer realm="%s/v2/token",service="arka"`, f.kernel.BaseURL()) {
			t.Fatalf("legacy discovery challenge: %q", got)
		}
		for _, repo := range []api.Repository{hosted, proxy, group} {
			token := legacy.token(t, "repository:"+repo.Name+"/"+image+":pull", "")
			path := "/v2/" + repo.Name + "/" + image + "/manifests/latest"
			legacy.request(t, "HEAD", path, token, "", 200)
			_, got := legacy.request(t, "GET", path, token, "", 200)
			if string(got) != ociTestManifest {
				t.Fatalf("%s: wrong manifest %q", repo.Name, got)
			}
		}
		proxyToken := legacy.token(t, "repository:"+proxy.Name+"/"+image+":pull", "")
		_, got := legacy.request(t, "GET", "/v2/"+proxy.Name+"/"+image+"/blobs/"+digest, proxyToken, "", 200)
		if string(got) != blob {
			t.Fatalf("wrong proxy blob %q", got)
		}
		nexus := "/repository/" + hosted.Name + "/v2/"
		legacy.request(t, "GET", nexus, "", "", 200)
		legacy.request(t, "HEAD", nexus+image+"/manifests/latest", legacy.token(t, "repository:"+hosted.Name+"/"+image+":pull", ""), "", 200)
		h, _ = legacy.request(t, "POST", nexus+image+"/blobs/uploads/", basic, "", 202)
		if !strings.HasPrefix(h.Get("Location"), f.kernel.BaseURL()+nexus+image+"/blobs/uploads/") {
			t.Fatalf("legacy Nexus Location: %q", h.Get("Location"))
		}
	})

	t.Run("anonymous scope and live access fail closed", func(t *testing.T) {
		legacy.request(t, "GET", "/v2/token?service=arka", "", "", 401)
		for _, scope := range []string{
			"", "repository:" + private.Name + "/" + privateImage + ":pull",
			"repository:missing/team/app:pull", "repository:" + raw.Name + "/team/app:pull",
			"repository:" + hosted.Name + ":pull", "repository:" + hosted.Name + "/../app:pull",
			"repository:" + hosted.Name + "/team/app:push", "repository:" + hosted.Name + "/team/app:pull,push",
		} {
			legacy.request(t, "GET", ociTokenPath(scope), "", "", 401)
		}
		valid := ociTokenPath("repository:" + hosted.Name + "/" + image + ":pull")
		legacy.request(t, "GET", valid+"&scope=repository:oci-public/other:pull", "", "", 401)
		legacy.request(t, "GET", strings.Replace(valid, "service=arka", "service=other", 1), "", "", 401)
		legacy.request(t, "GET", valid, "admin:invalid-password", "", 401)
		legacy.request(t, "GET", "/v2/"+private.Name+"/"+privateImage+"/manifests/latest", "", "", 401)

		token := mapped.token(t, "repository:"+image+":pull", "")
		mapped.request(t, "GET", "/v2/"+image+"/manifests/latest", token, "", 200)
		mapped.request(t, "GET", "/v2/"+privateImage+"/manifests/latest", token, "", 401)
		mapped.request(t, "GET", "/api/v1/auth/me", token, "", 401)
		mapped.request(t, "GET", valid, token, "", 401)
		mapped.request(t, "GET", "/v2/", token, "", 401)
		legacy.request(t, "GET", "/v2/"+group.Name+"/"+image+"/manifests/latest", token, "", 401)
		alias := ociTestEndpoint{server: direct, host: "alias.example"}
		alias.request(t, "GET", "/v2/"+image+"/manifests/latest", token, "", 401)
		legacy.request(t, "GET", "/repository/"+raw.Name+"/document", token, "", 401)

		privateToken := mapped.token(t, "repository:"+privateImage+":pull", "")
		mapped.request(t, "GET", "/v2/"+privateImage+"/manifests/latest", privateToken, "", 404)
		mapped.request(t, "GET", "/v2/"+privateImage+"/blobs/"+privateDigest, privateToken, "", 404)
		_, tags := mapped.request(t, "GET", "/v2/"+privateImage+"/tags/list", privateToken, "", 200)
		if !bytes.Contains(tags, []byte(`"tags":[]`)) {
			t.Fatalf("group exposed private tags: %s", tags)
		}
		_, err := f.auth.UpdateRepository(f.ctx, group.ID, api.UpdateRepositoryRequest{AnonymousRead: new(false)})
		mustOperations(t, err)
		mapped.request(t, "GET", "/v2/"+image+"/manifests/latest", token, "", 401)
		mapped.request(t, "GET", ociTokenPath("repository:"+image+":pull"), "", "", 401)
		_, err = f.auth.UpdateRepository(f.ctx, group.ID, api.UpdateRepositoryRequest{AnonymousRead: new(true)})
		mustOperations(t, err)
	})

	t.Run("mapped split upload follows external locations", func(t *testing.T) {
		headers, _ := mapped.request(t, "GET", "/v2", "", "", 401)
		if got := headers.Get("WWW-Authenticate"); got != `Bearer realm="http://registry.example:5443/v2/token",service="arka"` {
			t.Fatalf("mapped discovery challenge: %q", got)
		}
		mapped.request(t, "GET", "/v2/", basic, "", 200)
		apiToken, err := f.auth.CreateMyToken(f.ctx, api.CreateAPITokenRequest{Name: "oci-docker", ExpiresInDays: 1})
		mustOperations(t, err)
		session := mapped.token(t, "", "admin:"+apiToken.Plaintext)
		mapped.request(t, "GET", "/v2/", session, "", 200)
		mapped.request(t, "GET", "/v2/", apiToken.Plaintext, "", 200)
		for _, candidate := range []ociTestEndpoint{mapped, {server: direct, host: "read-only.example"}} {
			for _, action := range []struct{ method, path string }{
				{"POST", "/blobs/uploads/"}, {"PATCH", "/blobs/uploads/fake"}, {"GET", "/blobs/uploads/fake"},
				{"PUT", "/manifests/anonymous"}, {"DELETE", "/manifests/latest"}, {"DELETE", "/blobs/" + digest},
			} {
				h, _ := candidate.request(t, action.method, "/v2/"+image+action.path, "", "", 401)
				if got := h.Get("WWW-Authenticate"); !strings.Contains(got, `scope="repository:`+image+`:push"`) {
					t.Fatalf("anonymous %s challenge: %q", action.method, got)
				}
			}
		}
		ociTestEndpoint{server: direct, host: "read-only.example"}.request(t, "POST", "/v2/"+image+"/blobs/uploads/", basic, "", 405)
		ociTestEndpoint{server: direct, host: "broken.example"}.request(t, "POST", "/v2/"+image+"/blobs/uploads/", basic, "", 404)

		locationPath := func(h http.Header, expected string) string {
			t.Helper()
			location := h.Get("Location")
			if !strings.HasPrefix(location, mappedOrigin+"/v2/"+image+expected) {
				t.Fatalf("wrong mapped Location: %q", location)
			}
			return strings.TrimPrefix(location, mappedOrigin)
		}
		blobBody := "part one + part two"
		blobDigest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(blobBody)))
		h, _ := mapped.request(t, "POST", "/v2/"+image+"/blobs/uploads/", session, "", 202)
		start := locationPath(h, "/blobs/uploads/")
		if h.Get("Docker-Upload-UUID") == "" || !strings.HasSuffix(start, "?offset=0") {
			t.Fatalf("bad upload start: %v", h)
		}
		mapped.request(t, "GET", start, "", "", 401)
		mapped.request(t, "GET", start, mapped.token(t, "repository:"+image+":pull", ""), "", 401)
		h, _ = mapped.request(t, "PATCH", start, session, "part one", 202)
		next := locationPath(h, "/blobs/uploads/")
		h, _ = mapped.request(t, "GET", next, session, "", 204)
		if got := locationPath(h, "/blobs/uploads/"); got != next || h.Get("Range") != "0-7" {
			t.Fatalf("wrong upload status: %v", h)
		}
		mapped.request(t, "HEAD", next, session, "", 204)
		h, _ = mapped.request(t, "PUT", next+"&digest="+blobDigest, session, " + part two", 201)
		blobPath := locationPath(h, "/blobs/"+blobDigest)
		_, got := mapped.request(t, "GET", blobPath, mapped.token(t, "repository:"+image+":pull", ""), "", 200)
		if string(got) != blobBody {
			t.Fatalf("wrong chunked blob: %q", got)
		}

		h, _ = mapped.request(t, "PUT", "/v2/"+image+"/manifests/mapped", session, ociTestManifest, 201)
		manifest := locationPath(h, "/manifests/sha256:")
		mapped.request(t, "GET", manifest, session, "", 200)
		legacy.request(t, "GET", "/v2/"+hosted.Name+"/"+image+"/manifests/mapped", "", "", 200)
		mapped.request(t, "DELETE", "/v2/"+image+"/manifests/mapped", session, "", 202)
		legacy.request(t, "GET", "/v2/"+hosted.Name+"/"+image+"/manifests/mapped", "", "", 404)
	})

	t.Run("trusted forwarded origin and legacy fallback", func(t *testing.T) {
		forwarded := ociTestEndpoint{server: trusted, host: "backend.internal", headers: http.Header{
			"X-Forwarded-Host": {"PRIVATE.EXAMPLE:6443"}, "X-Forwarded-Proto": {"https"},
		}}
		h, _ := forwarded.request(t, "GET", "/v2/"+privateImage+"/manifests/latest", "", "", 401)
		if got := h.Get("WWW-Authenticate"); got != `Bearer realm="https://private.example:6443/v2/token",service="arka",scope="repository:team/secret:pull"` {
			t.Fatalf("trusted host challenge: %q", got)
		}
		forwarded.request(t, "GET", ociTokenPath("repository:"+privateImage+":pull"), "", "", 401)
		h, _ = forwarded.request(t, "POST", "/v2/"+privateImage+"/blobs/uploads/", basic, "", 202)
		if got := h.Get("Location"); !strings.HasPrefix(got, "https://private.example:6443/v2/"+privateImage+"/blobs/uploads/") {
			t.Fatalf("trusted host Location: %q", got)
		}

		forwarded.headers["X-Forwarded-Host"] = []string{"legacy.example:8443"}
		h, _ = forwarded.request(t, "GET", "/v2/"+private.Name+"/"+privateImage+"/manifests/latest", "", "", 401)
		if got := h.Get("WWW-Authenticate"); got != `Bearer realm="https://legacy.example:8443/v2/token",service="arka",scope="repository:oci-private/team/secret:pull"` {
			t.Fatalf("trusted legacy challenge: %q", got)
		}
		h, _ = forwarded.request(t, "POST", "/repository/"+private.Name+"/v2/"+privateImage+"/blobs/uploads/", basic, "", 202)
		if got := h.Get("Location"); !strings.HasPrefix(got, "https://legacy.example:8443/repository/"+private.Name+"/v2/"+privateImage+"/blobs/uploads/") {
			t.Fatalf("trusted Nexus Location: %q", got)
		}

		spoofed := ociTestEndpoint{server: direct, host: "legacy.example:8443", headers: http.Header{
			"X-Forwarded-Host": {"registry.example:5443"}, "X-Forwarded-Proto": {"https"},
		}}
		h, _ = spoofed.request(t, "GET", "/v2/", "", "", 401)
		if got := h.Get("WWW-Authenticate"); !strings.Contains(got, `realm="`+f.kernel.BaseURL()+`/v2/token"`) {
			t.Fatalf("untrusted headers changed legacy challenge: %q", got)
		}
		spoofed.request(t, "GET", "/v2/"+image+"/manifests/latest", "", "", 404)
		spoofed.request(t, "GET", "/v2/"+hosted.Name+"/"+image+"/manifests/latest", "", "", 200)
		spoofed.host = mapped.host
		spoofed.headers["X-Forwarded-Host"] = []string{"attacker.example"}
		h, _ = spoofed.request(t, "POST", "/v2/"+image+"/blobs/uploads/", basic, "", 202)
		if got := h.Get("Location"); !strings.HasPrefix(got, mappedOrigin+"/v2/"+image+"/blobs/uploads/") {
			t.Fatalf("untrusted headers changed mapped Location: %q", got)
		}
		forwarded.headers["X-Forwarded-Host"] = []string{"registry.example, attacker.example"}
		forwarded.request(t, "GET", "/v2/", "", "", 400)
	})

	t.Run("nested group discovery filters upstream tags through every ancestor", func(t *testing.T) {
		privateProxy := create("oci-discovery-proxy", "proxy", false)
		inner := create("oci-discovery-inner", "group", false, privateProxy.ID)
		outer := create("oci-discovery-outer", "group", false, inner.ID)
		reader, err := f.auth.CreateUser(f.ctx, api.CreateUserRequest{
			Username: "oci-discovery-reader", Password: "oci-discovery-password", Role: "member",
		})
		mustOperations(t, err)
		for _, spec := range []struct {
			repo api.Repository
			tags string
		}{{outer, "visible|middle-hidden"}, {inner, "visible"}, {privateProxy, "visible|middle-hidden"}} {
			selector, err := f.auth.CreateContentSelector(f.ctx, api.ContentSelectorInput{
				Name:       "oci-discovery-" + spec.repo.ID,
				Expression: `path =~ "/manifests/tags/` + image + `/(` + spec.tags + `)$"`,
			})
			mustOperations(t, err)
			_, err = f.auth.UpsertRepositoryGrant(f.ctx, spec.repo.ID, api.UpsertGrantRequest{
				UserID: reader.ID, Permission: "read", SelectorID: selector.ID,
			})
			mustOperations(t, err)
		}
		const credential = "oci-discovery-reader:oci-discovery-password"
		path := "/v2/" + outer.Name + "/" + image
		_, raw := legacy.request(t, http.MethodGet, path+"/tags/list", credential, "", http.StatusOK)
		var result struct {
			Tags []string `json:"tags"`
		}
		mustOperations(t, json.Unmarshal(raw, &result))
		if len(result.Tags) != 1 || result.Tags[0] != "visible" {
			t.Fatalf("unexpected upstream tag view: %s", raw)
		}
		legacy.request(t, http.MethodGet, path+"/manifests/visible", credential, "", http.StatusOK)
		legacy.request(t, http.MethodGet, path+"/manifests/middle-hidden", credential, "", http.StatusNotFound)
	})

	t.Run("digest pull continues to an authorized group member", func(t *testing.T) {
		first := create("oci-digest-first", "hosted", false)
		second := create("oci-digest-second", "hosted", false)
		aggregate := create("oci-digest-group", "group", false, first.ID, second.ID)
		member, err := f.auth.CreateUser(f.ctx, api.CreateUserRequest{
			Username: "oci-digest-reader", Password: "oci-digest-password", Role: "member",
		})
		mustOperations(t, err)
		digestRef := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(ociTestManifest)))
		for _, grant := range []struct {
			repoID, path string
		}{{aggregate.ID, ""}, {first.ID, "manifests/tags/" + image + "/unrelated"}, {second.ID, "manifests/digests/" + image + "/" + digestRef + "/published"}} {
			_, err := f.auth.UpsertRepositoryGrant(f.ctx, grant.repoID, api.UpsertGrantRequest{
				UserID: member.ID, Permission: "read", PathPrefix: grant.path,
			})
			mustOperations(t, err)
		}
		target := "/" + image + "/manifests/" + digestRef
		legacy.request(t, http.MethodPut, "/v2/"+second.Name+target, basic, ociTestManifest, http.StatusCreated)
		const reader = "oci-digest-reader:oci-digest-password"
		legacy.request(t, http.MethodGet, "/v2/"+first.Name+target, reader, "", http.StatusForbidden)
		_, raw := legacy.request(t, http.MethodGet, "/v2/"+aggregate.Name+target, reader, "", http.StatusOK)
		if string(raw) != ociTestManifest {
			t.Fatalf("group manifest: %s", raw)
		}
	})

	t.Run("blocked outbound serves cached tag and digest without reaching upstream", func(t *testing.T) {
		offline := create("oci-offline-proxy", "proxy", true)
		target := "/v2/" + offline.Name + "/" + image + "/manifests/"
		headers, _ := legacy.request(t, http.MethodGet, target+"latest", basic, "", http.StatusOK)
		const digestHeader = "Docker-Content-Digest"
		digest := headers.Get(digestHeader)
		if digest == "" {
			t.Fatal("warm tag did not return a digest")
		}
		_, err := f.auth.UpdateRepository(f.ctx, offline.ID, api.UpdateRepositoryRequest{
			ProxyPolicy: &api.ProxyPolicyPatch{OutboundBlocked: new(true)},
		})
		mustOperations(t, err)
		before := upstreamRequests.Load()
		legacy.request(t, http.MethodGet, target+"latest", basic, "", http.StatusOK)
		h, raw := legacy.request(t, http.MethodGet, target+digest, basic, "", http.StatusOK)
		if h.Get(digestHeader) != digest || string(raw) != ociTestManifest || upstreamRequests.Load() != before {
			t.Fatalf("offline digest changed content or reached upstream: digest=%q upstream requests=%d", h.Get(digestHeader), upstreamRequests.Load()-before)
		}
	})

	t.Run("oversized chunked proxy manifest leaves no cached assets", func(t *testing.T) {
		path := "/v2/" + proxy.Name + "/" + image + "/manifests/oversized"
		_, raw := legacy.request(t, http.MethodGet, path, basic, "", http.StatusRequestEntityTooLarge)
		if !strings.Contains(string(raw), `"code":"MANIFEST_INVALID"`) {
			t.Fatalf("wrong OCI error: %s", raw)
		}
		id, err := domain.ParseRepoID(proxy.ID)
		mustOperations(t, err)
		_, err = f.kernel.Store().GetAssetByPath(f.ctx, id, "manifests/tags/"+image+"/oversized")
		if !domain.IsCode(err, domain.ErrCodeNotFound) {
			t.Fatalf("oversized tag unexpectedly persisted: %v", err)
		}
	})

	t.Run("mapped RBAC and content selectors use the complete image name", func(t *testing.T) {
		member, err := f.auth.CreateUser(f.ctx, api.CreateUserRequest{Username: "oci-member", Password: "oci-member-password", Role: "member"})
		mustOperations(t, err)
		selector, err := f.auth.CreateContentSelector(f.ctx, api.ContentSelectorInput{
			Name: "oci-image-" + private.ID, Expression: `path =~ "/team/blobs/uploads/app/manifests/.*" || path =~ "/manifests/(sha256/.*|tags/team/blobs/uploads/app/.*)"`,
		})
		mustOperations(t, err)
		_, err = f.auth.UpsertRepositoryGrant(f.ctx, private.ID, api.UpsertGrantRequest{
			UserID: member.ID, Permission: "write", PathPrefix: image, SelectorID: selector.ID,
		})
		mustOperations(t, err)
		privateEndpoint := ociTestEndpoint{server: direct, host: "PRIVATE.EXAMPLE:5000"}
		const creds = "oci-member:oci-member-password"
		path := "/v2/" + image + "/manifests/scoped"
		privateEndpoint.request(t, "PUT", path, creds, ociTestManifest, 201)
		privateEndpoint.request(t, "GET", path, creds, "", 200)
		privateEndpoint.request(t, "GET", "/v2/"+privateImage+"/manifests/latest", creds, "", 403)
		privateEndpoint.request(t, "PUT", "/v2/"+privateImage+"/manifests/blocked", creds, ociTestManifest, 403)
		privateEndpoint.request(t, "POST", "/v2/"+image+"/blobs/uploads/", creds, "", 403)
	})
}
