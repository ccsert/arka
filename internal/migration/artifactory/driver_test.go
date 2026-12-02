package artifactory

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func TestPreflightAndTopology(t *testing.T) {
	for _, tc := range []struct {
		name, mount string
		src         domain.MigrationSource
		auth        func(*http.Request) bool
	}{
		{"basic", "/artifactory", domain.MigrationSource{Username: "user", Password: "secret"}, func(r *http.Request) bool {
			user, pw, ok := r.BasicAuth()
			return ok && user == "user" && pw == "secret"
		}},
		{"access token", "/artifactory", domain.MigrationSource{BearerToken: "secret"}, func(r *http.Request) bool {
			return r.Header.Get("Authorization") == "Bearer secret"
		}},
		{"api key", "", domain.MigrationSource{Password: "secret"}, func(r *http.Request) bool {
			return r.Header.Get("X-JFrog-Art-Api") == "secret" && r.Header.Get("Authorization") == ""
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				path, ok := strings.CutPrefix(r.URL.Path, tc.mount+"/api/")
				if !ok {
					http.NotFound(w, r)
					return
				}
				if path != "system/ping" && !tc.auth(r) {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				switch path {
				case "system/ping":
					fmt.Fprint(w, "OK")
				case "system/version":
					fmt.Fprint(w, `{"version":"7.119.0"}`)
				case "repositories":
					fmt.Fprint(w, `[
						{"key":"maven-local","type":"LOCAL","packageType":"Gradle"},
						{"key":"maven-central","type":"REMOTE","packageType":"Maven"},
						{"key":"maven-virtual","type":"VIRTUAL","packageType":"Ivy"},
						{"key":"containers","type":"LOCAL","packageType":"Docker"},
						{"key":"apt-local","type":"LOCAL","packageType":"Debian"},
						{"key":"gems-local","type":"LOCAL","packageType":"Gems"},
						{"key":"raw-local","type":"LOCAL","packageType":"Generic"},
						{"key":"unsupported","type":"LOCAL","packageType":"bazel"},
						{"key":"federated","type":"FEDERATED","packageType":"Generic"}]`)
				case "repositories/maven-central":
					fmt.Fprint(w, `{"url":"https://repo.maven.apache.org/maven2/"}`)
				case "repositories/maven-virtual":
					fmt.Fprint(w, `{"repoLayoutRef":"maven-2-default","repositories":["maven-local","maven-central"]}`)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			src := tc.src
			src.BaseURL = server.URL
			if tc.name == "basic" {
				src.BaseURL += tc.mount + "/"
			}
			d := New()
			report, err := d.Preflight(t.Context(), src)
			if err != nil {
				t.Fatal(err)
			}
			if !report.Reachable || !report.RepositoriesReadable || !report.RepositorySettingsReadable ||
				report.Version != "7.119.0" || report.HostedCount != 6 || report.ProxyCount != 1 || report.GroupCount != 1 ||
				report.OtherTypeCount != 1 || report.SupportedCount != 7 || report.UnsupportedCount != 2 {
				t.Fatalf("unexpected preflight %+v", report)
			}
			var got []string
			for _, r := range report.Repositories {
				got = append(got, r.Format)
				if r.Public == nil || *r.Public {
					t.Errorf("authenticated Artifactory inventory did not mark %q private", r.Name)
				}
			}
			want := []string{"maven", "maven", "maven", "oci", "apt", "rubygems", "raw", "", ""}
			if !reflect.DeepEqual(got, want) || report.Repositories[1].UpstreamURL != "https://repo.maven.apache.org/maven2/" ||
				!reflect.DeepEqual(report.Repositories[2].MemberNames, []string{"maven-local", "maven-central"}) {
				t.Fatalf("unexpected repositories %+v", report.Repositories)
			}
			src.Username, src.Password, src.BearerToken = "", "", ""
			if err := d.TestConnection(t.Context(), src); err == nil {
				t.Fatal("public ping masked invalid credentials")
			}
		})
	}
}

func TestDeepListAndStream(t *testing.T) {
	const payload = "Artifactory package"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(payload)))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/artifactory/api/system/ping":
			fmt.Fprint(w, "OK")
		case "/artifactory/api/repositories":
			fmt.Fprint(w, `[{"key":"rpm","type":"LOCAL","packageType":"RPM"}]`)
		case "/artifactory/api/storage/rpm":
			q := r.URL.Query()
			if !q.Has("list") || q.Get("deep") != "1" || q.Get("listFolders") != "0" {
				t.Errorf("wrong File List query %s", r.URL.RawQuery)
			}
			fmt.Fprintf(w, `{"files":[
				{"uri":"/rpms/pkg 2.rpm","size":"%d","folder":"false","sha2":%q,"lastModified":"2026-01-02T00:00:00Z"},
				{"uri":"/old.rpm","lastModified":"2026-01-01T00:00:00Z"},
				{"uri":"/x/repodata/repomd.xml"},
				{"uri":"/.jfrog/internal"},
				{"uri":"/folders","size":"-1","folder":"true"}
			]}`, len(payload), digest)
		case "/artifactory/rpm/rpms/pkg 2.rpm":
			w.Header().Set("Content-Type", "application/x-rpm")
			fmt.Fprint(w, payload)
		case "/artifactory/rpm/partial":
			w.WriteHeader(http.StatusPartialContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	d := New()
	src := domain.MigrationSource{BaseURL: srv.URL}
	full, err := d.ListAssets(t.Context(), src, "rpm", "")
	if err != nil || len(full.Items) != 2 {
		t.Fatalf("full inventory %+v, %v", full, err)
	}
	since := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	delta, err := d.ListAssetsSince(t.Context(), src, "rpm", "", &since)
	if err != nil || len(delta.Items) != 1 {
		t.Fatalf("delta inventory %+v, %v", delta, err)
	}
	a := delta.Items[0]
	if a.SHA256 != digest || a.SizeBytes != int64(len(payload)) || !a.SizeKnown || !a.ModifiedAt.Equal(since) {
		t.Fatalf("asset evidence %+v", a)
	}
	body, ct, err := d.DownloadAsset(t.Context(), src, a)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(body)
	body.Close()
	if err != nil || string(data) != payload || ct != "application/x-rpm" {
		t.Fatalf("stream %q %q %v", data, ct, err)
	}
	if _, _, err := d.DownloadAsset(t.Context(), src, spi.RemoteAsset{DownloadURL: srv.URL + "/artifactory/rpm/partial"}); err == nil {
		t.Fatal("partial download was accepted")
	}
}

func TestDockerInventoryPrefersIndexAndRetainsSharedBlob(t *testing.T) {
	digest := strings.Repeat("1", 64)
	page := spi.RemoteAssetPage{}
	seen := make(map[string]int)
	for _, path := range []string{
		"team/app/latest/manifest.json", "team/app/latest/list.manifest.json", "team/app/latest/manifest.json",
		"team/app/latest/sha256__" + digest, "team/app/1.0/sha256__" + digest,
	} {
		if err := addDockerAsset(&page, seen, spi.RemoteAsset{Path: path, DownloadURL: path}); err != nil {
			t.Fatal(err)
		}
	}
	if len(page.Items) != 2 || page.Items[0].Path != "v2/team/app/manifests/latest" ||
		!strings.HasSuffix(page.Items[0].DownloadURL, "/list.manifest.json") ||
		page.Items[1].Path != "blobs/"+digest || page.Items[1].SHA256 != digest {
		t.Fatalf("Docker inventory %+v", page.Items)
	}
}

func TestArtifactoryRedirectDoesNotForwardAPIKey(t *testing.T) {
	blob := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-JFrog-Art-Api") != "" || r.Header.Get("Authorization") != "" {
			t.Error("asset redirect leaked the source credential")
		}
		if r.URL.Path == "/signed" {
			http.Redirect(w, r, "/asset", http.StatusTemporaryRedirect)
			return
		}
		fmt.Fprint(w, "blob")
	}))
	defer blob.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-JFrog-Art-Api") != "fixture-api-key" {
			t.Error("initial request did not authenticate")
		}
		http.Redirect(w, r, blob.URL+"/signed", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	src := domain.MigrationSource{BaseURL: srv.URL, Password: "fixture-api-key"}
	body, _, err := New().DownloadAsset(t.Context(), src, spi.RemoteAsset{DownloadURL: srv.URL + "/repo/blob"})
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	got, err := io.ReadAll(body)
	if err != nil || string(got) != "blob" {
		t.Fatalf("redirected body %q, %v", got, err)
	}
}

func TestIvyRequiresMavenLayout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/artifactory/api/system/ping":
			fmt.Fprint(w, "OK")
		case "/artifactory/api/system/version":
			fmt.Fprint(w, `{"version":"7.119.0"}`)
		case "/artifactory/api/repositories":
			fmt.Fprint(w, `[{"key":"ivy-native","type":"LOCAL","packageType":"Ivy"},
				{"key":"ivy-maven","type":"LOCAL","packageType":"Ivy","repoLayoutRef":"maven-2-default"}]`)
		case "/artifactory/api/repositories/ivy-native":
			fmt.Fprint(w, `{"repoLayoutRef":"ivy-default"}`)
		case "/artifactory/api/storage/ivy-maven":
			fmt.Fprint(w, `{"files":[{"uri":"/org/example/pkg/1.0/pkg-1.0.jar"}]}`)
		case "/artifactory/api/storage/ivy-native":
			t.Error("attempted to enumerate unsupported Ivy layout")
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	d := New()
	src := domain.MigrationSource{BaseURL: srv.URL}
	report, err := d.Preflight(t.Context(), src)
	if err != nil || report.SupportedCount != 1 || report.UnsupportedCount != 1 ||
		report.Repositories[0].Supported || !strings.Contains(report.Repositories[0].Unsupported, "maven-2-default") ||
		report.Repositories[1].Format != "maven" || report.Repositories[1].Public != nil {
		t.Fatalf("Ivy layout compatibility %+v, %v", report, err)
	}
	if _, err := d.ListAssets(t.Context(), src, "ivy-native", ""); !domain.IsCode(err, domain.ErrCodeInvalidInput) {
		t.Fatalf("unsupported Ivy inventory: %v", err)
	}
	page, err := d.ListAssets(t.Context(), src, "ivy-maven", "")
	if err != nil || len(page.Items) != 1 || page.Items[0].SourceFormat != "maven" {
		t.Fatalf("supported Ivy inventory: %+v %v", page, err)
	}
}

type forbiddenRequest func(*http.Request) (*http.Response, error)

func (f forbiddenRequest) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRejectPlaintextSourceCredentials(t *testing.T) {
	for _, src := range []domain.MigrationSource{
		{Username: "user", Password: "password"},
		{BearerToken: "token"},
		{Password: "api-key"},
	} {
		src.BaseURL = "http://fixture.example"
		d := New()
		d.api.Transport = forbiddenRequest(func(*http.Request) (*http.Response, error) {
			t.Error("made a plaintext request with configured credentials")
			return nil, fmt.Errorf("unexpected request")
		})
		if _, err := d.Preflight(t.Context(), src); !domain.IsCode(err, domain.ErrCodeInvalidInput) {
			t.Fatalf("expected HTTPS requirement, got %v", err)
		}
	}
}
