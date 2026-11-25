package huggingface

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func TestHostedModelFilesAndMetadata(t *testing.T) {
	rt, repo := newRuntime(), testRepo("models", domain.RepoTypeHosted)
	const config = "org/demo/resolve/main/config.json"
	const weights = "org/demo/resolve/main/weights/model.safetensors"
	request(t, rt, repo, "PUT", config, strings.NewReader("{}"), false, 403)
	request(t, rt, repo, "PUT", config, strings.NewReader("{}"), true, 201)
	w := request(t, rt, repo, "PUT", "models/"+weights, strings.NewReader("0123456789"), true, 201)
	hash := w.Header().Get("X-Checksum-Sha256")
	if hash == "" || rt.coordinate.Namespace != "org" || rt.coordinate.Version != "main" {
		t.Fatalf("hash %q coordinate %+v", hash, rt.coordinate)
	}
	w = request(t, rt, repo, "GET", "api/models/org/demo", nil, false, 200)
	var model modelInfo
	if err := json.Unmarshal(w.Body.Bytes(), &model); err != nil || model.ID != "org/demo" || len(model.Siblings) != 2 ||
		model.Siblings[1].LFS == nil || model.Siblings[1].LFS.SHA256 != hash {
		t.Fatalf("model=%+v err=%v body=%s", model, err, w.Body)
	}
	w = request(t, rt, repo, "GET", "api/models/org/demo/tree/main/weights", nil, false, 200)
	if strings.Contains(w.Body.String(), "config.json") || !strings.Contains(w.Body.String(), hash) {
		t.Fatal(w.Body)
	}
	request(t, rt, repo, "HEAD", "api/models/org/demo/revision/main", nil, false, 200)
	w = request(t, rt, repo, "GET", "api/models?search=not-present", nil, false, 200)
	if w.Body.String() != "[]" {
		t.Fatal(w.Body)
	}
	w = request(t, rt, repo, "GET", weights, nil, false, 206, "Range", "bytes=2-4")
	if w.Body.String() != "234" || w.Header().Get("X-Linked-Etag") != fmt.Sprintf("%q", hash) || w.Header().Get("X-Linked-Size") != "10" ||
		w.Header().Get("X-Repo-Commit") != "main" || !rt.writeOptions.AllowPresignRedirect {
		t.Fatalf("download: %s %v", w.Body, w.Header())
	}
	request(t, rt, repo, "GET", weights, nil, false, 304, "If-None-Match", w.Header().Get("ETag"))
	request(t, rt, repo, "HEAD", weights, nil, false, 200)
	request(t, rt, repo, "GET", "api/whoami-v2", nil, false, 401)
	w = request(t, rt, repo, "GET", "api/whoami-v2", nil, true, 200)
	if !strings.Contains(w.Body.String(), `"name":"ci"`) {
		t.Fatal(w.Body)
	}
	request(t, rt, repo, "DELETE", config, nil, true, 204)
	request(t, rt, repo, "GET", config, nil, false, 404)
}

func TestLFSBatchAndVerifiedUpload(t *testing.T) {
	rt, repo := newRuntime(), testRepo("hf", domain.RepoTypeHosted)
	const batch = "example.git/info/lfs/objects/batch"
	const data = "weights"
	oid := fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
	w := request(t, rt, repo, "PUT", "example/resolve/main/file.bin", strings.NewReader(data), true, 201)
	if w.Header().Get("X-Checksum-Sha256") != oid {
		t.Fatal(w.Header())
	}
	batchBody := func(op, target string, size int) *strings.Reader {
		return strings.NewReader(fmt.Sprintf(`{"operation":%q,"objects":[{"oid":%q,"size":%d}]}`, op, target, size))
	}
	w = request(t, rt, repo, "POST", batch, batchBody("download", oid, len(data)), false, 200)
	if !strings.Contains(w.Body.String(), "https://arka.test/repository/hf/lfs/objects/"+oid) || w.Header().Get("Content-Type") != lfsMediaType {
		t.Fatal(w.Body)
	}
	request(t, rt, repo, "GET", "lfs/objects/"+oid, nil, false, 200)
	newOID := fmt.Sprintf("%x", sha256.Sum256([]byte("next")))
	request(t, rt, repo, "POST", batch, batchBody("upload", newOID, 4), false, 403)
	w = request(t, rt, repo, "POST", batch, batchBody("upload", newOID, 4), true, 200)
	if !strings.Contains(w.Body.String(), `"upload":{"href"`) {
		t.Fatal(w.Body)
	}
	request(t, rt, repo, "PUT", "lfs/objects/"+newOID, strings.NewReader("wrong"), true, 400)
	request(t, rt, repo, "PUT", "lfs/objects/"+newOID, strings.NewReader("next"), true, 200)
	w = request(t, rt, repo, "POST", batch, batchBody("upload", newOID, 4), true, 200)
	if strings.Contains(w.Body.String(), "actions") {
		t.Fatal(w.Body)
	}
	request(t, rt, repo, "HEAD", "lfs/objects/"+newOID, nil, false, 200)
}

func TestProxyCachePolicyAndAuthorizedGroup(t *testing.T) {
	rt := newRuntime()
	local, proxy, group := testRepo("local", domain.RepoTypeHosted), testRepo("proxy", domain.RepoTypeProxy), testRepo("group", domain.RepoTypeGroup)
	rt.members = []domain.Repository{local, proxy}
	const pinnedSHA = "0123456789abcdef0123456789abcdef01234567"
	rt.upstream["org/model/resolve/main/config.json"] = []byte("remote-config")
	rt.upstream["org/model/resolve/main/weights.bin"] = []byte("remote-weights")
	rt.upstream["org/model/resolve/"+pinnedSHA+"/weights.bin"] = []byte("pinned-weights")
	rt.upstream["api/models?search=cold"] = []byte(`[{"id":"org/cold-model","sha":"main","siblings":[]}]`)
	rt.upstream["api/models/org/model"] = []byte(`{"id":"org/model","sha":"upstream","siblings":[{"rfilename":"config.json","size":13},{"rfilename":"weights.bin","size":14}]}`)
	rt.upstream["api/models/org/model/tree/main?recursive=true"] = []byte(`[{"type":"file","path":"weights.bin","size":14,"oid":"hash"}]`)
	request(t, rt, proxy, "GET", "org/model/resolve/main/config.json", nil, false, 200)
	if !rt.deref[len(rt.deref)-1].Mutable {
		t.Fatal("branch config.json should use metadata TTL")
	}
	request(t, rt, proxy, "HEAD", "org/model/resolve/main/weights.bin", nil, false, 200)
	if !rt.deref[len(rt.deref)-1].Mutable {
		t.Fatal("mutable branch weights must revalidate with metadata TTL to stay consistent with branch config")
	}
	request(t, rt, proxy, "HEAD", "org/model/resolve/"+pinnedSHA+"/weights.bin", nil, false, 200)
	if rt.deref[len(rt.deref)-1].Mutable {
		t.Fatal("commit-pinned weights should use immutable artifact TTL")
	}
	coldSearch := request(t, rt, proxy, "GET", "api/models?search=cold", nil, false, 200)
	if !strings.Contains(coldSearch.Body.String(), "org/cold-model") {
		t.Fatalf("cold proxy search failed: %s", coldSearch.Body)
	}
	request(t, rt, local, "PUT", "org/model/resolve/main/config.json", strings.NewReader("local"), true, 201)
	w := request(t, rt, group, "GET", "api/models/org/model", nil, false, 200)
	if !strings.Contains(w.Body.String(), `"rfilename":"config.json","size":5`) || !strings.Contains(w.Body.String(), "weights.bin") {
		t.Fatal(w.Body)
	}
	w = request(t, rt, group, "GET", "api/models/org/model/tree/main", nil, false, 200)
	if !strings.Contains(w.Body.String(), "config.json") || !strings.Contains(w.Body.String(), "weights.bin") {
		t.Fatal(w.Body)
	}
	request(t, rt, group, "GET", "org/model/resolve/main/weights.bin", nil, false, 200)
	rt.denied[proxy.ID] = true
	request(t, rt, group, "GET", "org/model/resolve/main/weights.bin", nil, false, 404)
	rt.denied[group.ID] = true
	request(t, rt, group, "GET", "api/models", nil, false, 403)
}

func TestModelPathAndImport(t *testing.T) {
	d := New()
	for _, path := range []string{"", "org/model/resolve/main/../file", "org//model", "model/resolve/main/file\\bad"} {
		if _, _, err := d.ParsePath(path); err == nil {
			t.Fatalf("accepted %q", path)
		}
	}
	for _, path := range []string{"solo/resolve/main/file", "models/solo/resolve/main/file"} {
		clean, coord, err := d.ParsePath(path)
		if err != nil || clean != "models/solo/resolve/main/file" || coord == nil || coord.Name != "solo" || coord.Namespace != "" {
			t.Fatalf("parse %q: %q %+v %v", path, clean, coord, err)
		}
	}
	rt, repo := newRuntime(), testRepo("hf", domain.RepoTypeHosted)
	asset, err := d.ImportAsset(t.Context(), rt, repo, "solo/resolve/main/file", "text/plain", strings.NewReader("test"), "")
	if err != nil || asset.Path != "models/solo/resolve/main/file" {
		t.Fatalf("import %+v %v", asset, err)
	}
}

type streamRuntime struct {
	spi.Runtime
	body io.ReadCloser
}

func (rt streamRuntime) PutAsset(ctx context.Context, req spi.PutAssetRequest) (domain.Asset, error) {
	if req.Body != rt.body {
		return domain.Asset{}, domain.Internal("upload body was wrapped or buffered", nil)
	}
	return rt.Runtime.PutAsset(ctx, req)
}

func TestModelPutStreamsOriginalRequestBody(t *testing.T) {
	rt, repo := newRuntime(), testRepo("hf", domain.RepoTypeHosted)
	rel := "api/resolve/main/model.gguf"
	r := httptest.NewRequest(http.MethodPut, "/repository/hf/"+rel, strings.NewReader("weight"))
	w := httptest.NewRecorder()
	New().Serve(w, r, spi.ProtocolRequest{Repository: repo, RelPath: rel, Principal: domain.Principal{Authenticated: true}},
		streamRuntime{Runtime: rt, body: r.Body})
	if w.Code != http.StatusCreated || rt.coordinate == nil || rt.coordinate.Name != "api" {
		t.Fatalf("streamed upload: %d %s %+v", w.Code, w.Body, rt.coordinate)
	}
}

func TestHuggingFaceCLISnapshot(t *testing.T) {
	cli, err := exec.LookPath("hf")
	if err != nil {
		t.Skip("Hugging Face CLI unavailable")
	}
	rt, repo := newRuntime(), testRepo("hf", domain.RepoTypeHosted)
	for path, payload := range map[string]string{"config.json": "{}", "weights/model.safetensors": "fixture"} {
		request(t, rt, repo, "PUT", "org/demo/resolve/main/"+path, strings.NewReader(payload), true, 201)
	}
	driver := New()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		prefix := "/repository/hf/"
		rel, ok := strings.CutPrefix(r.URL.Path, prefix)
		if !ok {
			http.NotFound(w, r)
			return
		}
		driver.Serve(w, r, spi.ProtocolRequest{Repository: repo, RelPath: rel}, bareRuntime{rt})
	}))
	defer server.Close()
	tmp := t.TempDir()
	dir := filepath.Join(tmp, "model")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, cli, "download", "org/demo", "--local-dir", dir)
	cmd.Env = append(cmd.Environ(), "HF_ENDPOINT="+server.URL+"/repository/hf", "HF_HOME="+filepath.Join(tmp, "cache"),
		"HF_TOKEN=", "HF_HUB_DISABLE_PROGRESS_BARS=1", "HF_HUB_DISABLE_TELEMETRY=1", "HF_HUB_DISABLE_IMPLICIT_TOKEN=1",
		"HF_HUB_DISABLE_UPDATE_CHECK=1", "NO_PROXY=localhost,127.0.0.1")
	if raw, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("hf download: %v %s", err, raw)
	}
	for path, expected := range map[string]string{"config.json": "{}", "weights/model.safetensors": "fixture"} {
		raw, err := os.ReadFile(filepath.Join(dir, path))
		if err != nil || string(raw) != expected {
			t.Fatalf("downloaded %s: %q %v", path, raw, err)
		}
	}
}
