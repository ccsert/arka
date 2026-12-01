package e2e

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/formats/oci"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

const (
	m4Mode   = "X-Arka-Proxy-Download-Mode"
	m4Reason = "X-Arka-Proxy-Download-Reason"
)

type slowProxyBody struct {
	payload     string
	declared    int
	checksum    string
	beforeFirst <-chan struct{}
	headersSent chan struct{}
	firstSent   chan struct{}
	release     chan struct{}
	finished    chan struct{}
	once        sync.Once
}

func newSlowProxyBody(t *testing.T, payload string) *slowProxyBody {
	t.Helper()
	b := &slowProxyBody{payload: payload, firstSent: make(chan struct{}), release: make(chan struct{}), finished: make(chan struct{})}
	t.Cleanup(b.finish)
	return b
}

func (b *slowProxyBody) finish() { b.once.Do(func() { close(b.release) }) }

func (b *slowProxyBody) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	defer close(b.finished)
	if b.declared > 0 {
		w.Header().Set("Content-Length", strconv.Itoa(b.declared))
	}
	if b.checksum != "" {
		w.Header().Set("X-Checksum-Sha256", b.checksum)
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	if b.beforeFirst != nil {
		w.WriteHeader(http.StatusOK)
		_ = http.NewResponseController(w).Flush()
		close(b.headersSent)
		select {
		case <-b.beforeFirst:
		case <-r.Context().Done():
			return
		}
	}
	first, rest := b.payload[:16], b.payload[16:]
	_, _ = io.WriteString(w, first)
	_ = http.NewResponseController(w).Flush()
	close(b.firstSent)
	select {
	case <-b.release:
		_, _ = io.WriteString(w, rest)
	case <-r.Context().Done():
	}
}

type proxyResponse struct {
	resp *http.Response
	err  error
	at   time.Time
}

func waitM4Signal(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for upstream")
	}
}

func m4Response(t *testing.T, response <-chan proxyResponse) proxyResponse {
	t.Helper()
	select {
	case got := <-response:
		mustV10(t, got.err)
		t.Cleanup(func() { _ = got.resp.Body.Close() })
		return got
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for proxy response")
		return proxyResponse{}
	}
}

func TestLiveM4StreamingProxy(t *testing.T) {
	ctx, pg, cli, server, blob := newSupplyChainFixture(t, oci.New())
	stageDir := t.TempDir()
	t.Setenv("TMPDIR", stageDir)
	for _, format := range []string{"raw", "oci"} {
		t.Run(format, func(t *testing.T) {
			feeds := new(sync.Map)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				feed, ok := feeds.LoadAndDelete(r.URL.Path)
				if !ok {
					http.NotFound(w, r)
					return
				}
				feed.(*slowProxyBody).ServeHTTP(w, r)
			}))
			t.Cleanup(upstream.Close)
			repo, err := cli.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "progressive-" + format, Format: format, Type: "proxy", Upstream: &api.UpstreamConfigInput{URL: upstream.URL}})
			mustV10(t, err)
			if repo.Upstream == nil || repo.Upstream.StreamingDownloadEnabled {
				t.Fatalf("streaming must default false: %+v", repo.Upstream)
			}
			enable := true
			_, err = cli.UpdateRepository(ctx, repo.ID, api.UpdateRepositoryRequest{Upstream: &api.UpstreamConfigInput{StreamingDownloadEnabled: &enable}})
			mustV10(t, err)
			reloaded, err := cli.GetRepository(ctx, repo.ID)
			mustV10(t, err)
			if reloaded.Upstream == nil || !reloaded.Upstream.StreamingDownloadEnabled || reloaded.Upstream.URL != upstream.URL {
				t.Fatalf("streaming patch failed to preserve the origin: %+v", reloaded.Upstream)
			}
			repoID, err := domain.ParseRepoID(repo.ID)
			mustV10(t, err)
			request := func(ctx context.Context, path string) <-chan proxyResponse {
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+path, nil)
				mustV10(t, err)
				req.Header.Set("Authorization", "Bearer "+cli.Token)
				out := make(chan proxyResponse, 1)
				httpClient := *server.Client()
				httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
				go func() {
					resp, err := httpClient.Do(req)
					out <- proxyResponse{resp: resp, err: err, at: time.Now()}
				}()
				return out
			}
			paths := func(name, digest string) (cache, remote, downstream string) {
				if format == "raw" {
					return name + ".bin", "/" + name + ".bin", "/repository/" + repo.Name + "/" + name + ".bin"
				}
				return "blobs/" + digest, "/v2/sample/blobs/sha256:" + digest, "/v2/" + repo.Name + "/sample/blobs/sha256:" + digest
			}
			assertNoCache := func(path string) {
				t.Helper()
				if _, err := pg.GetAssetByPath(ctx, repoID, path); !domain.IsCode(err, domain.ErrCodeNotFound) {
					t.Fatalf("partial response %s became visible in cache: %v", path, err)
				}
			}
			assertCache := func(path, payload string) {
				t.Helper()
				asset, err := pg.GetAssetByPath(ctx, repoID, path)
				mustV10(t, err)
				if asset.SHA256 != sha256Hex([]byte(payload)) || asset.SizeBytes != int64(len(payload)) || asset.CachedAt == nil {
					t.Fatalf("cache metadata: %+v", asset)
				}
				body, err := blob.Open(ctx, asset.ObjectKey())
				mustV10(t, err)
				defer body.Close()
				data, err := io.ReadAll(body)
				mustV10(t, err)
				if string(data) != payload {
					t.Fatalf("cache bytes: %q", data)
				}
			}
			assertStageRemoved := func() {
				t.Helper()
				for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
					matches, err := filepath.Glob(filepath.Join(stageDir, "arka-proxy-download-*"))
					mustV10(t, err)
					if len(matches) == 0 {
						return
					}
				}
				t.Fatal("progressive proxy staging file was not removed")
			}
			bufferedResponse := func(feed *slowProxyBody, pending <-chan proxyResponse, key string) proxyResponse {
				t.Helper()
				waitM4Signal(t, feed.firstSent)
				select {
				case early := <-pending:
					if early.resp != nil {
						early.resp.Body.Close()
					}
					t.Fatalf("buffered proxy answered before upstream completed: %v", early.err)
				case <-time.After(250 * time.Millisecond):
				}
				assertNoCache(key)
				feed.finish()
				waitM4Signal(t, feed.finished)
				return m4Response(t, pending)
			}
			payload := strings.Repeat(fmt.Sprintf("%s progressive cache payload ", format), 8)
			cache, remote, downstream := paths("progressive", sha256Hex([]byte(payload)))
			feed := newSlowProxyBody(t, payload)
			feed.declared = len(payload)
			feeds.Store(remote, feed)
			begin := time.Now()
			pending := request(ctx, downstream)
			waitM4Signal(t, feed.firstSent)
			got := m4Response(t, pending)
			if got.resp.StatusCode != http.StatusOK || got.resp.Header.Get(m4Mode) != "streaming" {
				t.Fatalf("expected streaming: %d %v", got.resp.StatusCode, got.resp.Header)
			}
			first := make([]byte, 16)
			_, err = io.ReadFull(got.resp.Body, first)
			mustV10(t, err)
			firstByte := time.Since(begin)
			assertNoCache(cache)
			time.Sleep(250 * time.Millisecond)
			feed.finish()
			waitM4Signal(t, feed.finished)
			upstreamComplete := time.Since(begin)
			rest, err := io.ReadAll(got.resp.Body)
			mustV10(t, err)
			if string(first)+string(rest) != payload {
				t.Fatalf("stream bytes did not match upstream")
			}
			assertCache(cache, payload)
			assertStageRemoved()
			t.Logf("%s streaming TTFB=%s, upstream complete=%s, verified cache bytes=%d", format, firstByte.Round(time.Millisecond), upstreamComplete.Round(time.Millisecond), len(payload))

			for _, failure := range []string{"truncated", "checksum", "disconnect"} {
				content := "M4 " + format + " " + failure + " payload segment two"
				digest := sha256Hex([]byte(content))
				if failure == "checksum" {
					digest = sha256Hex([]byte(content + " expected"))
				}
				key, origin, path := paths(failure, digest)
				part := newSlowProxyBody(t, content)
				if failure == "truncated" {
					part.declared = len(content) + 32
				}
				if failure == "checksum" && format == "raw" {
					part.checksum = digest
				}
				feeds.Store(origin, part)
				requestCtx, cancel := context.WithCancel(ctx)
				t.Cleanup(cancel)
				bad := m4Response(t, request(requestCtx, path))
				if bad.resp.Header.Get(m4Mode) != "streaming" {
					t.Fatalf("%s was not streaming: %v", failure, bad.resp.Header)
				}
				_, err = io.ReadFull(bad.resp.Body, first)
				mustV10(t, err)
				if failure == "disconnect" {
					cancel()
				} else {
					part.finish()
				}
				_, readErr := io.ReadAll(bad.resp.Body)
				if readErr == nil {
					t.Fatalf("%s was reported as a complete downstream response", failure)
				}
				waitM4Signal(t, part.finished)
				assertStageRemoved()
				assertNoCache(key)
				cancel()
			}

			releaseAge := 30
			_, err = cli.UpdateRepository(ctx, repo.ID, api.UpdateRepositoryRequest{ProxyPolicy: &api.ProxyPolicyPatch{MinimumReleaseAgeMinutes: &releaseAge}})
			mustV10(t, err)
			coolPayload := "unverified release age payload " + format
			coolKey, coolOrigin, coolPath := paths("cooldown", sha256Hex([]byte(coolPayload)))
			coolFeed := newSlowProxyBody(t, coolPayload)
			feeds.Store(coolOrigin, coolFeed)
			cooled := bufferedResponse(coolFeed, request(ctx, coolPath), coolKey)
			coolResponse, err := io.ReadAll(cooled.resp.Body)
			mustV10(t, err)
			if cooled.resp.StatusCode != http.StatusServiceUnavailable || cooled.resp.Header.Get(m4Mode) != "buffered" || cooled.resp.Header.Get(m4Reason) != "release_age_enforced" || strings.Contains(string(coolResponse), coolPayload[:16]) {
				t.Fatalf("release age bypass: %d %v %q", cooled.resp.StatusCode, cooled.resp.Header, coolResponse)
			}
			releaseAge = 0
			_, err = cli.UpdateRepository(ctx, repo.ID, api.UpdateRepositoryRequest{ProxyPolicy: &api.ProxyPolicyPatch{MinimumReleaseAgeMinutes: &releaseAge}})
			mustV10(t, err)
			group, err := cli.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "guarded-group-" + format, Format: format, Type: "group", MemberIDs: []string{repo.ID}})
			mustV10(t, err)
			gate := api.UpsertSecurityPolicyRequest{QuarantineEnabled: true, BlockUnscanned: true}
			_, err = cli.UpsertRepositorySecurityPolicy(ctx, repo.ID, gate)
			mustV10(t, err)
			groupPayload := "group scan gate payload " + format
			groupKey, groupOrigin, groupPath := paths("inherited", sha256Hex([]byte(groupPayload)))
			groupFeed := newSlowProxyBody(t, groupPayload)
			feeds.Store(groupOrigin, groupFeed)
			grouped := bufferedResponse(groupFeed, request(ctx, strings.Replace(groupPath, "/"+repo.Name+"/", "/"+group.Name+"/", 1)), groupKey)
			groupResponse, err := io.ReadAll(grouped.resp.Body)
			mustV10(t, err)
			if grouped.resp.StatusCode != http.StatusForbidden || grouped.resp.Header.Get(m4Mode) != "buffered" || grouped.resp.Header.Get(m4Reason) != "scan_gate_enforced" || strings.Contains(string(groupResponse), groupPayload[:16]) {
				t.Fatalf("inherited scan gate bypass: %d %v %q", grouped.resp.StatusCode, grouped.resp.Header, groupResponse)
			}

			for _, sample := range []struct{ name, content string }{
				{"approved", "approved M4 " + format + " fixture payload bytes"},
				{"scan-first", "scan required M4 " + format + " fixture payload bytes"},
				{"quarantined", "ARKA-TEST-CVE-CRITICAL-2026-0001 " + format + " protected payload bytes"},
			} {
				name, content := sample.name, sample.content
				digest := sha256Hex([]byte(content))
				key, origin, path := paths(name, digest)
				if name == "approved" {
					// The real guard checks an existing completed verdict keyed to these exact bytes.
					now := time.Now()
					_, err = pg.SaveVulnerabilityScan(ctx, domain.VulnerabilityScan{ID: domain.NewVulnerabilityScanID(), RepoID: repoID, AssetPath: key, SHA256: digest, Scanner: "builtin", Status: "completed", ScannedAt: &now})
					mustV10(t, err)
				}
				guarded := newSlowProxyBody(t, content)
				var allowFirst func()
				if name == "scan-first" {
					_, err = cli.UpsertRepositorySecurityPolicy(ctx, repo.ID, api.UpsertSecurityPolicyRequest{})
					mustV10(t, err)
					first := make(chan struct{})
					var once sync.Once
					allowFirst = func() { once.Do(func() { close(first) }) }
					t.Cleanup(allowFirst)
					guarded.beforeFirst, guarded.headersSent = first, make(chan struct{})
				}
				feeds.Store(origin, guarded)
				asked := time.Now()
				pending := request(ctx, path)
				if allowFirst != nil {
					waitM4Signal(t, guarded.headersSent)
					_, err = cli.UpsertRepositorySecurityPolicy(ctx, repo.ID, gate)
					mustV10(t, err)
					allowFirst()
				}
				gated := bufferedResponse(guarded, pending, key)
				data, err := io.ReadAll(gated.resp.Body)
				mustV10(t, err)
				want := http.StatusOK
				if name != "approved" {
					want = http.StatusForbidden
				}
				if gated.resp.StatusCode != want || gated.resp.Header.Get(m4Mode) != "buffered" || gated.resp.Header.Get(m4Reason) != "scan_gate_enforced" {
					t.Fatalf("scan-gated status=%d headers=%v body=%s", gated.resp.StatusCode, gated.resp.Header, data)
				}
				if name != "approved" {
					if strings.Contains(string(data), content[:16]) {
						t.Fatalf("quarantine exposed artifact bytes: %q", data)
					}
					queued, err := cli.TriggerRepositoryScan(ctx, repo.ID, api.TriggerScanRequest{AssetPath: key, SHA256: digest})
					mustV10(t, err)
					critical := name == "quarantined"
					awaitM4Scan(t, ctx, cli, queued.ID, critical)
					retry := m4Response(t, request(ctx, path))
					body, err := io.ReadAll(retry.resp.Body)
					mustV10(t, err)
					if critical && (retry.resp.StatusCode != http.StatusForbidden || strings.Contains(string(body), content[:16])) {
						t.Fatalf("completed critical scan did not keep the download blocked: %d %q", retry.resp.StatusCode, body)
					}
					if !critical && (retry.resp.StatusCode != http.StatusOK || string(body) != content) {
						t.Fatalf("completed clean scan did not allow the verified download: %d %q", retry.resp.StatusCode, body)
					}
				} else if string(data) != content {
					t.Fatalf("approved response bytes: %q", data)
				}
				assertCache(key, content)
				t.Logf("%s scan-gated case=%s status=%d TTFB=%s upstream sent no final bytes for 250ms", format, name, want, gated.at.Sub(asked).Round(time.Millisecond))
			}
			enable = false
			disabled, err := cli.UpdateRepository(ctx, repo.ID, api.UpdateRepositoryRequest{Upstream: &api.UpstreamConfigInput{StreamingDownloadEnabled: &enable}})
			mustV10(t, err)
			if disabled.Upstream == nil || disabled.Upstream.StreamingDownloadEnabled {
				t.Fatalf("explicit opt-out was not applied")
			}
		})
	}
}

func awaitM4Scan(t *testing.T, ctx context.Context, cli *client.Client, scanID string, critical bool) {
	t.Helper()
	for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		scan, err := cli.GetVulnerabilityScan(ctx, scanID)
		mustV10(t, err)
		if scan.Status == "completed" && (scan.CriticalCount > 0) == critical {
			return
		}
	}
	t.Fatalf("scanner verdict (critical=%t) not recorded for %s", critical, scanID)
}
