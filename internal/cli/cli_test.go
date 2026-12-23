package cli_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/buildinfo"
	"github.com/ccsert/arka/internal/cli"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestVersionCommand(t *testing.T) {
	version, commit, buildDate, legacy := buildinfo.Version, buildinfo.Commit, buildinfo.BuildDate, cli.Version
	t.Cleanup(func() {
		buildinfo.Version, buildinfo.Commit, buildinfo.BuildDate, cli.Version = version, commit, buildDate, legacy
	})
	buildinfo.Version, buildinfo.Commit, buildinfo.BuildDate = "", "abcd1234", "2026-11-28T00:00:00Z"
	cli.Version = "legacy-build"
	out, err := run(t, "version")
	if err != nil || out != "legacy-build\n" {
		t.Fatalf("legacy version output = %q, error = %v", out, err)
	}
	buildinfo.Version = "1.0.0-rc.1"
	assertRunJSON(t, `{"version":"1.0.0-rc.1","commit":"abcd1234","buildDate":"2026-11-28T00:00:00Z"}`, "version")
}

func TestManagementCommands(t *testing.T) {
	setupConfig(t, "")
	t.Setenv("ARKA_GCS_SERVICE_ACCOUNT_JSON", "fake-service-account-key")
	requestFile := filepath.Join(t.TempDir(), "request.json")
	if err := os.WriteFile(requestFile, []byte(`{"id":"oidc-test","issuerUrl":"https://id.example"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	const list = `{"items":[{"id":"example","name":"Example"}],"total":2}`
	for _, tc := range []struct {
		args                     []string
		method, target, body     string
		status                   int
		response, expectedOutput string
	}{
		{[]string{"users", "list"}, "GET", "/api/v1/users", "", 200, list, list},
		{[]string{"users", "create", "--username", "operator", "--password", "local-test-password"},
			"POST", "/api/v1/users", `{"username":"operator","role":"member","password":"local-test-password"}`, 201, `{"username":"operator"}`, `{"username":"operator"}`},
		{[]string{"tokens", "list"}, "GET", "/api/v1/tokens", "", 200, list, list},
		{[]string{"tokens", "create", "--name", "ci", "--scope", "read,write", "--expires-in-days", "30"},
			"POST", "/api/v1/tokens", `{"name":"ci","scopes":["read","write"],"expiresInDays":30}`, 201, `{"plaintext":"once"}`, `{"plaintext":"once"}`},
		{[]string{"tokens", "revoke", "token-1"}, "DELETE", "/api/v1/tokens/token-1", "", 204, "", `{"success":true}`},
		{[]string{"security", "licenses", "get", "repo"}, "GET", "/api/v1/repositories/repo/security/policy",
			"", 200, `{"licensePolicyMode":"off"}`, `{"licensePolicyMode":"off"}`},
		{[]string{"security", "licenses", "set", "repo", "--mode", "audit", "--deny", "GPL-3.0-only", "--block-unknown=false", "--clear-allowlist"},
			"PUT", "/api/v1/repositories/repo/security/license-policy",
			`{"licensePolicyMode":"audit","deniedLicenses":["GPL-3.0-only"],"allowedLicenses":[],"blockUnknownLicense":false}`, 200,
			`{"licensePolicyMode":"audit"}`, `{"licensePolicyMode":"audit"}`},
		{[]string{"security", "licenses", "summary", "repo", "--top", "4"}, "GET",
			"/api/v1/repositories/repo/security/license-compliance?top=4", "", 200, list, list},
		{[]string{"audits", "list", "--limit", "2", "--offset", "0"}, "GET", "/api/v1/audits?limit=2&offset=0", "", 200, list, list},
		{[]string{"repos", "update", "repo/a", "--description", "", "--online=false"},
			"PATCH", "/api/v1/repositories/repo%2Fa", `{"description":"","online":false}`, 200, `{"name":"updated"}`, `{"name":"updated"}`},
		{[]string{"repos", "create", "--name", "stream", "--type", "proxy", "--upstream-url", "https://example.test", "--streaming-download-enabled"},
			"POST", "/api/v1/repositories", `{"name":"stream","format":"raw","type":"proxy","upstream":{"url":"https://example.test","pullThroughPersist":true,"streamingDownloadEnabled":true}}`,
			201, `{"upstream":{"streamingDownloadEnabled":true}}`, `{"upstream":{"streamingDownloadEnabled":true}}`},
		{[]string{"repos", "update", "repo", "--streaming-download-enabled=false"}, "PATCH", "/api/v1/repositories/repo",
			`{"upstream":{"streamingDownloadEnabled":false}}`, 200, `{"upstream":{"streamingDownloadEnabled":false}}`, `{"upstream":{"streamingDownloadEnabled":false}}`},
		{[]string{"repo", "delete-directory", "repo", "pkg", "--confirm", "pkg", "--expected-fingerprint", strings.Repeat("a", 64), "--recovery-days", "3"},
			"POST", "/api/v1/repositories/repo/directories/delete", `{"prefix":"pkg","confirmPrefix":"pkg","expectedFingerprint":"` + strings.Repeat("a", 64) + `","recoveryDays":3}`, 200, `{"prefix":"pkg","deletedCount":2,"deletedBytes":10}`, `{"prefix":"pkg","deletedCount":2,"deletedBytes":10}`},
		{[]string{"assets", "delete", "repo", "--path", "file", "--expected-sha256", strings.Repeat("a", 64), "--recovery-days", "3"}, "DELETE", "/api/v1/repositories/repo/assets?expectedSha256=" + strings.Repeat("a", 64) + "&path=file&recoveryDays=3", "", 204, "", `{"success":true}`},
		{[]string{"retention", "history", "repo", "--recoverable-only"}, "GET", "/api/v1/repositories/repo/retention/history?recoverableOnly=true", "", 200, `{"items":[],"total":0}`, `{"items":[],"total":0}`},
		{[]string{"assets", "delete", "repo", "--path", "path/a + b"}, "DELETE",
			"/api/v1/repositories/repo/assets?path=path%2Fa+%2B+b", "", 204, "", `{"success":true}`},
		{[]string{"properties", "set", "repo", "asset", "--data", `{"properties":[{"key":"qa.status","value":"approved"}]}`}, "PUT",
			"/api/v1/repositories/repo/assets/asset/properties", `{"properties":[{"key":"qa.status","value":"approved"}]}`, 200, list, list},
		{[]string{"builds", "list", "--property", "branch=main", "--property", "note=a=b,c"}, "GET",
			"/api/v1/builds?property=branch%3Dmain&property=note%3Da%3Db%2Cc", "", 200, list, list},
		{[]string{"builds", "promote", "build", "--data", `{"sourceRepositoryId":"s","targetRepositoryId":"t","dryRun":true}`}, "POST",
			"/api/v1/builds/build/promote", `{"sourceRepositoryId":"s","targetRepositoryId":"t","dryRun":true}`,
			200, `{"status":"planned"}`, `{"status":"planned"}`},
		{[]string{"retention", "library", "list"}, "GET", "/api/v1/retention-policies", "", 200, list, list},
		{[]string{"retention", "library", "publish", "--data", `{"name":"CI","pathPrefix":"ci/","keepLatest":5}`}, "POST", "/api/v1/retention-policies", `{"name":"CI","pathPrefix":"ci/","keepLatest":5}`, 201, `{"name":"CI","version":1}`, `{"name":"CI","version":1}`},
		{[]string{"retention", "library", "bind", "policy", "--data", `{"repoIds":["repo"],"action":"attach"}`}, "POST", "/api/v1/retention-policies/policy/bindings", `{"repoIds":["repo"],"action":"attach"}`, 204, "", `{"success":true}`},
		{[]string{"retention", "get", "repo"}, "GET", "/api/v1/repositories/repo/retention", "", 200, `{"enabled":true}`, `{"enabled":true}`},
		{[]string{"retention", "set", "repo", "--data", `{"enabled":true}`}, "PUT", "/api/v1/repositories/repo/retention",
			`{"enabled":true}`, 200, `{"enabled":true}`, `{"enabled":true}`},
		{[]string{"retention", "run", "repo", "--dry-run=false", "--plan-id", "reviewed"}, "POST", "/api/v1/repositories/repo/retention/run",
			`{"dryRun":false,"planId":"reviewed"}`, 200, `{"dryRun":false}`, `{"dryRun":false}`},
		{[]string{"retention", "run", "repo", "--dry-run"}, "POST", "/api/v1/repositories/repo/retention/run",
			`{"dryRun":true}`, 200, `{"dryRun":true,"semantic":{"grouping":"oci_manifest_digest","retainedGroups":1,"deletedGroups":1,"protectedSharedLayers":1}}`,
			`{"dryRun":true,"semantic":{"grouping":"oci_manifest_digest","retainedGroups":1,"deletedGroups":1,"protectedSharedLayers":1}}`},
		{[]string{"pools", "create", "gcs-primary", "--driver", "gcs", "--bucket", "my-gcs-bucket", "--prefix", "arka", "--gcs-auth-mode", "service_account_json"},
			"POST", "/api/v1/storage-pools", `{"name":"gcs-primary","driver":"gcs","bucket":"my-gcs-bucket","prefix":"arka","authMode":"service_account_json","serviceAccountJson":"fake-service-account-key"}`,
			201, `{"driver":"gcs","config":{"hasServiceAccountJson":true}}`, `{"driver":"gcs","config":{"hasServiceAccountJson":true}}`},
		{[]string{"pools", "update", "gcs-id", "--replace-gcs-key"},
			"PATCH", "/api/v1/storage-pools/gcs-id", `{"serviceAccountJson":"fake-service-account-key"}`,
			200, `{"driver":"gcs","config":{"hasServiceAccountJson":true}}`, `{"driver":"gcs","config":{"hasServiceAccountJson":true}}`},
		{[]string{"oidc", "list"}, "GET", "/api/v1/auth/oidc/providers", "", 200, list, list},
		{[]string{"oidc", "upsert", requestFile}, "POST", "/api/v1/auth/oidc/providers", `{"id":"oidc-test","issuerUrl":"https://id.example"}`,
			200, `{"id":"oidc-test"}`, `{"id":"oidc-test"}`},
		{[]string{"oidc", "delete", "provider"}, "DELETE", "/api/v1/auth/oidc/providers/provider", "", 204, "", `{"success":true}`},
		{[]string{"webhooks", "deliveries", "hook", "--limit", "7"}, "GET", "/api/v1/webhooks/hook/deliveries?limit=7", "", 200, list, list},
		{[]string{"webhook", "replay", "delivery"}, "POST", "/api/v1/webhook-deliveries/delivery/replay", "", 200, `{"id":"delivery"}`, `{"id":"delivery"}`},
		{[]string{"migrate", "sources", "test", "source"}, "POST", "/api/v1/migrations/sources/source/test", "", 200, `{"ok":true}`, `{"ok":true}`},
		{[]string{"migration", "sources", "delete", "source"}, "DELETE", "/api/v1/migrations/sources/source", "", 204, "", `{"success":true}`},
		{[]string{"migration", "jobs", "--limit", "8"}, "GET", "/api/v1/migrations/jobs?limit=8", "", 200, list, list},
		{[]string{"migration", "jobs", "list"}, "GET", "/api/v1/migrations/jobs", "", 200, list, list},
		{[]string{"migration", "add-source", "--name", "old", "--base-url", "https://repo.example"}, "POST", "/api/v1/migrations/sources",
			`{"name":"old","driver":"nexus3","baseUrl":"https://repo.example"}`, 201, `{"id":"old"}`, `{"id":"old"}`},
		{[]string{"migration", "sources", "add", "--driver", "artifactory", "--name", "jfrog", "--base-url", "https://repo.example", "--password", "fixture-api-key"},
			"POST", "/api/v1/migrations/sources", `{"name":"jfrog","driver":"artifactory","baseUrl":"https://repo.example","password":"fixture-api-key"}`,
			201, `{"id":"jfrog"}`, `{"id":"jfrog"}`},
		{[]string{"migration", "sources", "add", "--driver", "harbor", "--name", "harbor", "--base-url", "https://registry.example", "--bearer-token", "fixture-token"},
			"POST", "/api/v1/migrations/sources", `{"name":"harbor","driver":"harbor","baseUrl":"https://registry.example","bearerToken":"fixture-token"}`,
			201, `{"id":"harbor"}`, `{"id":"harbor"}`},
		{[]string{"migration", "start", "--source-id", "harbor", "--source-repo", "project", "--target-repo-id", "target", "--since", "2026-10-02T00:00:00.123456789Z"},
			"POST", "/api/v1/migrations/jobs", `{"sourceId":"harbor","sourceRepoName":"project","targetRepoId":"target","since":"2026-10-02T00:00:00.123456789Z"}`,
			202, `{"id":"job"}`, `{"id":"job"}`},
		{[]string{"api", "call", "deleteRepositoryAsset", "--param", "id=repo/a", "--query", "path=a=b"}, "DELETE",
			"/api/v1/repositories/repo%2Fa/assets?path=a%3Db", "", 204, "", `{"success":true}`},
		{[]string{"api", "call", "upsertOIDCProvider", "--data", "@" + requestFile}, "POST", "/api/v1/auth/oidc/providers",
			`{"id":"oidc-test","issuerUrl":"https://id.example"}`, 200, `{"id":"oidc-test"}`, `{"id":"oidc-test"}`},
	} {
		t.Run(strings.Join(tc.args[:2], " ")+"/"+tc.method, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != tc.method || r.RequestURI != tc.target {
					t.Errorf("request = %s %s, want %s %s", r.Method, r.RequestURI, tc.method, tc.target)
				}
				if got := r.Header.Get("Authorization"); got != "Bearer test" {
					t.Errorf("Authorization = %q", got)
				}
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Errorf("read body: %v", err)
				} else if tc.body != "" {
					assertJSON(t, string(body), tc.body)
				} else if len(body) != 0 {
					t.Errorf("unexpected body: %q", body)
				}
				w.WriteHeader(tc.status)
				if tc.response != "" {
					io.WriteString(w, tc.response)
				}
			}))
			defer srv.Close()
			args := append([]string{"--url", srv.URL, "--token", "test", "--json"}, tc.args...)
			out, err := run(t, args...)
			if err != nil {
				t.Fatal(err)
			}
			assertJSON(t, out, tc.expectedOutput)
		})
	}
}

func TestProfilesOverridesLoginAndLogout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auth/me":
			io.WriteString(w, fmt.Sprintf(`{"authorization": %q}`, r.Header.Get("Authorization")))
		case "/api/v1/auth/login":
			if r.Header.Get("Authorization") != "" {
				t.Error("login forwarded a saved token")
			}
			io.WriteString(w, `{"token":"saved-session","user":{"username":"operator","role":"admin"}}`)
		default:
			t.Errorf("unexpected route: %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	path := setupConfig(t, fmt.Sprintf(`{"url":%q,"token":"legacy"}`, srv.URL))
	assertRunJSON(t, `{"authorization":"Bearer legacy"}`, "auth", "whoami")
	if err := os.WriteFile(path, []byte(fmt.Sprintf(`{"defaultProfile":"stage","profiles":{"stage":{"url":%q,"token":"stage"},"alt":{"url":%q,"token":"alt"}}}`, srv.URL, srv.URL)), 0o600); err != nil {
		t.Fatal(err)
	}
	assertRunJSON(t, `{"authorization":"Bearer stage"}`, "auth", "whoami")
	assertRunJSON(t, `{"authorization":"Bearer alt"}`, "auth", "whoami", "--profile", "alt")
	t.Setenv("ARKA_URL", srv.URL)
	t.Setenv("ARKA_TOKEN", "env")
	assertRunJSON(t, `{"authorization":"Bearer env"}`, "auth", "whoami")
	assertRunJSON(t, `{"authorization":"Bearer flag"}`, "auth", "whoami", "--token", "flag")
	assertRunJSON(t, `{"authorization":""}`, "auth", "whoami", "--token=")

	t.Setenv("ARKA_TOKEN", "")
	out, err := run(t, "auth", "login", "--profile", "alt", "--username", "operator", "--password", "test-password")
	if err != nil || !strings.Contains(out, "Logged in as operator") || strings.Contains(out, "saved-session") {
		t.Fatalf("login output %q, %v", out, err)
	}
	assertRunJSON(t, `{"authorization":"Bearer saved-session"}`, "auth", "whoami", "--profile", "alt")
	assertRunJSON(t, `{"success":true}`, "auth", "logout", "--profile", "alt")
	assertRunJSON(t, `{"authorization":""}`, "auth", "whoami", "--profile", "alt")
	assertRunJSON(t, `{"authorization":"Bearer stage"}`, "auth", "whoami")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("config mode = %o", info.Mode().Perm())
	}

	// Changing the destination must not forward the selected profile's token.
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, fmt.Sprintf(`{"authorization": %q}`, r.Header.Get("Authorization")))
	}))
	defer other.Close()
	t.Setenv("ARKA_URL", other.URL)
	assertRunJSON(t, `{"authorization":""}`, "auth", "whoami")
}

func TestMigrateVerifyProcessExitCodes(t *testing.T) {
	setupConfig(t, "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/v1/migrations/sources/source/verify" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		var input struct {
			SourceName string `json:"sourceRepoName"`
			TargetID   string `json:"targetRepoId"`
			Sample     int    `json:"shadowReadSample"`
			AllowExtra *bool  `json:"allowExtraInArka"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input.TargetID != "target" ||
			input.Sample != 4 || input.AllowExtra == nil || *input.AllowExtra != (input.SourceName == "ready") {
			t.Errorf("verification input = %+v, %v", input, err)
		}
		blockers := []api.MigrationParityBlocker{}
		if input.SourceName != "ready" {
			code, path := "source_inventory_incomplete", ""
			if input.SourceName != "stale" {
				code, path = input.SourceName, "artifact.bin"
			}
			blockers = append(blockers, api.MigrationParityBlocker{
				Code: code, Count: 1, Path: path, Detail: "parity evidence could not be established",
			})
		}
		_ = json.NewEncoder(w).Encode(api.VerifyMigrationResponse{
			SourceRepoName: input.SourceName, TargetRepoName: "target", ReadyForCutover: input.SourceName == "ready", Blockers: blockers,
		})
	}))
	defer srv.Close()
	for _, tc := range []struct {
		source, extra, output, code string
		exit                        int
		json                        bool
	}{
		{"ready", "--allow-extra", `"readyForCutover": true`, "", 0, true},
		{"stale", "--allow-extra=false", `"readyForCutover": false`, "source_inventory_incomplete", 1, true},
		{"stale", "--strict-extra", "NOT READY stale -> target", "source_inventory_incomplete", 1, false},
		{"byte_read_failed", "--strict-extra", `"path": "artifact.bin"`, "byte_read_failed", 1, true},
		{"source_digest_missing", "--strict-extra", "[artifact.bin]", "source_digest_missing", 1, false},
	} {
		t.Run(tc.output, func(t *testing.T) {
			args := []string{"-test.run=^TestCLIProcess$", "--", "--url", srv.URL, "migrate", "verify",
				"--source", "source", "--source-repo", tc.source, "--target-repo", "target", "--shadow-read", "4", tc.extra}
			if tc.json {
				args = append(args, "--json")
			}
			cmd := exec.CommandContext(t.Context(), os.Args[0], args...)
			cmd.Env = append(os.Environ(), "ARKA_TEST_CLI_PROCESS=1")
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
				t.Fatal(err)
			}
			if code := cmd.ProcessState.ExitCode(); code != tc.exit {
				t.Fatalf("exit = %d, want %d, stdout=%s stderr=%s", code, tc.exit, stdout.String(), stderr.String())
			}
			if !strings.Contains(stdout.String(), tc.output) || (tc.json && !json.Valid(stdout.Bytes())) {
				t.Fatalf("output = %q", stdout.String())
			}
			if tc.exit != 0 {
				if !strings.Contains(stdout.String(), tc.code) {
					t.Fatalf("structured blocker is missing from stdout: %q", stdout.String())
				}
				if !strings.Contains(stderr.String(), "migration cutover verification did not pass") {
					t.Fatalf("stderr = %q", stderr.String())
				}
			}
		})
	}
}

func TestCLIProcess(t *testing.T) {
	if os.Getenv("ARKA_TEST_CLI_PROCESS") != "1" {
		return
	}
	os.Args = append([]string{"arkactl"}, os.Args[slices.Index(os.Args, "--")+1:]...)
	os.Exit(cli.Execute())
}

func TestCatalogCompletionVersionAndInvalidCall(t *testing.T) {
	setupConfig(t, "")
	out, err := run(t, "api", "list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var operations []client.OperationSpec
	if err := json.Unmarshal([]byte(out), &operations); err != nil || !reflect.DeepEqual(operations, client.Operations) {
		t.Fatalf("api list returned %d operations, err=%v", len(operations), err)
	}
	for _, shell := range []string{"bash", "zsh", "fish", "powershell"} {
		out, err := run(t, "completion", shell)
		if err != nil || !strings.Contains(out, "arkactl") {
			t.Errorf("completion %s, err=%v", shell, err)
		}
	}
	out, err = run(t, "completion", "bash", "--json")
	var completion struct{ Shell, Script string }
	if err != nil || json.Unmarshal([]byte(out), &completion) != nil || completion.Shell != "bash" ||
		!strings.Contains(completion.Script, "__start_arkactl") {
		t.Fatalf("JSON completion failed: %v", err)
	}
	out, err = run(t, "version", "--json")
	if err != nil || !json.Valid([]byte(out)) || !strings.Contains(out, "version") {
		t.Fatalf("version = %q, %v", out, err)
	}
	out, err = run(t, "api", "call", "getRepository")
	if out != "" || err == nil || !strings.Contains(err.Error(), "requires path parameter") {
		t.Fatalf("invalid call = %q, %v", out, err)
	}
}

func TestAssetTransfersAndHumanOutput(t *testing.T) {
	setupConfig(t, "")
	const payload = "artifact bytes"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.RequestURI {
		case "PUT /repository/example/folder/a%20%23.txt":
			body, err := io.ReadAll(r.Body)
			if err != nil || string(body) != payload {
				t.Errorf("upload = %q, %v", body, err)
			}
			w.WriteHeader(http.StatusCreated)
		case "GET /repository/example/folder/a%20%23.txt":
			io.WriteString(w, payload)
		case "GET /repository/example/missing":
			w.WriteHeader(http.StatusNotFound)
		case "GET /api/v1/users":
			io.WriteString(w, `{"items":[{"username":"operator","role":"member"}],"total":1}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.RequestURI)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	t.Setenv("ARKA_URL", srv.URL)
	local := filepath.Join(t.TempDir(), "upload.txt")
	if err := os.WriteFile(local, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	assertRunJSON(t, `{"success":true}`, "asset", "upload", "example", "folder/a #.txt", local)
	local += ".download"
	assertRunJSON(t, `{"success":true}`, "assets", "download", "example", "folder/a #.txt", local)
	if _, err := run(t, "asset", "download", "example", "missing", local); err == nil {
		t.Fatal("expected download failure")
	}
	got, err := os.ReadFile(local)
	if err != nil || string(got) != payload {
		t.Fatalf("local download = %q, %v", got, err)
	}
	out, err := run(t, "users", "list")
	if err != nil || !strings.Contains(out, "USERNAME") || !strings.Contains(out, "operator") {
		t.Fatalf("human output = %q, %v", out, err)
	}
}

func setupConfig(t *testing.T, config string) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("ARKA_URL", "")
	t.Setenv("ARKA_TOKEN", "")
	path := filepath.Join(dir, ".config", "arka", "config.json")
	if config != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := cli.NewRootCmd()
	var out, stderr bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&stderr)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(t.Context())
	if stderr.Len() != 0 {
		t.Errorf("unexpected stderr: %s", stderr.String())
	}
	return out.String(), err
}

func assertRunJSON(t *testing.T, want string, args ...string) {
	t.Helper()
	out, err := run(t, append(args, "--json")...)
	if err != nil {
		t.Fatal(err)
	}
	assertJSON(t, out, want)
}

func assertJSON(t *testing.T, got, want string) {
	t.Helper()
	var same, expected any
	if e := json.Unmarshal([]byte(got), &same); e != nil {
		t.Errorf("invalid JSON %q: %v", got, e)
		return
	}
	if e := json.Unmarshal([]byte(want), &expected); e != nil || !reflect.DeepEqual(same, expected) {
		t.Errorf("JSON = %s, want %s", got, want)
	}
}
