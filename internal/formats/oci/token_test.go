package oci

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type unauthorizedRuntime struct {
	*mockRuntime
}

func (u *unauthorizedRuntime) Authorize(_ context.Context, _ domain.Principal, _ domain.Repository, _ domain.Permission) error {
	return domain.Unauthorized("authentication required")
}

func TestDistributionBearerChallenge(t *testing.T) {
	gotNoScope := spi.DistributionBearerChallenge("https://registry.example.com/", "")
	wantNoScope := `Bearer realm="https://registry.example.com/v2/token",service="arka"`
	if gotNoScope != wantNoScope {
		t.Fatalf("challenge without scope mismatch:\n got: %s\nwant: %s", gotNoScope, wantNoScope)
	}

	gotWithScope := spi.DistributionBearerChallenge("https://registry.example.com", "repository:docker-hosted/team/app:pull")
	wantWithScope := `Bearer realm="https://registry.example.com/v2/token",service="arka",scope="repository:docker-hosted/team/app:pull"`
	if gotWithScope != wantWithScope {
		t.Fatalf("challenge with scope mismatch:\n got: %s\nwant: %s", gotWithScope, wantWithScope)
	}

	gotEmptyBase := spi.DistributionBearerChallenge("", "repository:oci/img:push")
	wantEmptyBase := `Bearer realm="/v2/token",service="arka",scope="repository:oci/img:push"`
	if gotEmptyBase != wantEmptyBase {
		t.Fatalf("challenge with empty baseURL mismatch:\n got: %s\nwant: %s", gotEmptyBase, wantEmptyBase)
	}
}

func TestServeV2UnauthorizedBearerChallenges(t *testing.T) {
	d := New()
	rt := &unauthorizedRuntime{mockRuntime: newMockRuntime()}
	repo := domain.Repository{
		ID:     domain.NewRepoID(),
		Name:   "docker-hosted",
		Format: "oci",
		Type:   domain.RepoTypeHosted,
	}
	baseURL := "https://registry.example.com"
	digest := "sha256:" + strings.Repeat("a", 64)

	cases := []struct {
		name      string
		method    string
		restPath  string
		wantScope string
	}{
		{
			name:      "version check",
			method:    http.MethodGet,
			restPath:  "",
			wantScope: "",
		},
		{
			name:      "manifest pull",
			method:    http.MethodGet,
			restPath:  "team/app/manifests/latest",
			wantScope: "repository:docker-hosted/team/app:pull",
		},
		{
			name:      "blob pull",
			method:    http.MethodHead,
			restPath:  "team/app/blobs/" + digest,
			wantScope: "repository:docker-hosted/team/app:pull",
		},
		{
			name:      "tags list",
			method:    http.MethodGet,
			restPath:  "team/app/tags/list",
			wantScope: "repository:docker-hosted/team/app:pull",
		},
		{
			name:      "blob upload start",
			method:    http.MethodPost,
			restPath:  "team/app/blobs/uploads/",
			wantScope: "repository:docker-hosted/team/app:push",
		},
		{
			name:      "blob upload patch",
			method:    http.MethodPatch,
			restPath:  "team/app/blobs/uploads/session-1",
			wantScope: "repository:docker-hosted/team/app:push",
		},
		{
			name:      "manifest push",
			method:    http.MethodPut,
			restPath:  "team/app/manifests/1.0.0",
			wantScope: "repository:docker-hosted/team/app:push",
		},
		{
			name:      "manifest delete",
			method:    http.MethodDelete,
			restPath:  "team/app/manifests/1.0.0",
			wantScope: "repository:docker-hosted/team/app:push",
		},
		{
			name:      "blob delete",
			method:    http.MethodDelete,
			restPath:  "team/app/blobs/" + digest,
			wantScope: "repository:docker-hosted/team/app:push",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, "/v2/docker-hosted/"+tc.restPath, nil)
			rec := httptest.NewRecorder()
			d.ServeV2(rec, req, spi.ProtocolRequest{Repository: repo, RelPath: tc.restPath, BaseURL: baseURL}, false, rt)

			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("expected 401, got %d: %s", rec.Code, rec.Body.String())
			}
			if v := rec.Header().Get("Docker-Distribution-Api-Version"); v != "registry/2.0" {
				t.Fatalf("missing Docker-Distribution-Api-Version header: %q", v)
			}
			wantHeader := spi.DistributionBearerChallenge(baseURL, tc.wantScope)
			if got := rec.Header().Get("WWW-Authenticate"); got != wantHeader {
				t.Fatalf("WWW-Authenticate mismatch:\n got: %s\nwant: %s", got, wantHeader)
			}

			var errResp struct {
				Errors []struct {
					Code string `json:"code"`
				} `json:"errors"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil || len(errResp.Errors) == 0 || errResp.Errors[0].Code != "UNAUTHORIZED" {
				t.Fatalf("unexpected OCI error payload: %s", rec.Body.String())
			}
		})
	}

	// Also verify Nexus-compatible Serve emits the same Bearer challenge.
	nexusReq := httptest.NewRequest(http.MethodGet, "/repository/docker-hosted/v2/team/app/manifests/latest", nil)
	nexusRec := httptest.NewRecorder()
	d.Serve(nexusRec, nexusReq, spi.ProtocolRequest{
		Repository: repo,
		RelPath:    "v2/team/app/manifests/latest",
		Principal:  domain.AnonymousPrincipal(),
		BaseURL:    baseURL,
	}, rt)
	wantNexusHeader := spi.DistributionBearerChallenge(baseURL, "repository:docker-hosted/team/app:pull")
	if nexusRec.Code != http.StatusUnauthorized || nexusRec.Header().Get("WWW-Authenticate") != wantNexusHeader {
		t.Fatalf("Nexus Serve 401 challenge mismatch: status=%d header=%q want=%q", nexusRec.Code, nexusRec.Header().Get("WWW-Authenticate"), wantNexusHeader)
	}
}

func TestV2ResourceMatchesImageNamespaceAndUploadStatus(t *testing.T) {
	d := New()
	for _, tc := range []struct {
		path, image string
		upload      bool
	}{
		{"team/blobs/uploads/app/manifests/latest", "team/blobs/uploads/app", false},
		{"team/manifests/app/blobs/sha256:123", "team/manifests/app", false},
		{"team/blobs/uploads/tags/list", "team/blobs/uploads", false},
		{"team/tags/app/blobs/uploads/", "team/tags/app", true},
		{"team/tags/app/blobs/uploads/session", "team/tags/app", true},
		{"", "", false},
	} {
		resource, err := d.V2Resource(tc.path)
		if err != nil || resource.Image != tc.image || resource.Upload != tc.upload {
			t.Errorf("%s: resource=%+v err=%v", tc.path, resource, err)
		}
	}
}
