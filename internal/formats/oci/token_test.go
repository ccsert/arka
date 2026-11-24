package oci

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type unauthorizedRuntime struct {
	*mockRuntime
}

func (u *unauthorizedRuntime) Authorize(_ context.Context, _ domain.Principal, _ domain.Repository, _ domain.Permission) error {
	return domain.Unauthorized("authentication required")
}

func TestBuildBearerChallenge(t *testing.T) {
	gotNoScope := BuildBearerChallenge("https://registry.example.com/", "")
	wantNoScope := `Bearer realm="https://registry.example.com/v2/token",service="arka"`
	if gotNoScope != wantNoScope {
		t.Fatalf("challenge without scope mismatch:\n got: %s\nwant: %s", gotNoScope, wantNoScope)
	}

	gotWithScope := BuildBearerChallenge("https://registry.example.com", "repository:docker-hosted/team/app:pull")
	wantWithScope := `Bearer realm="https://registry.example.com/v2/token",service="arka",scope="repository:docker-hosted/team/app:pull"`
	if gotWithScope != wantWithScope {
		t.Fatalf("challenge with scope mismatch:\n got: %s\nwant: %s", gotWithScope, wantWithScope)
	}

	gotEmptyBase := BuildBearerChallenge("", "repository:oci/img:push")
	wantEmptyBase := `Bearer realm="/v2/token",service="arka",scope="repository:oci/img:push"`
	if gotEmptyBase != wantEmptyBase {
		t.Fatalf("challenge with empty baseURL mismatch:\n got: %s\nwant: %s", gotEmptyBase, wantEmptyBase)
	}
}

func TestWriteTokenResponse(t *testing.T) {
	issuedAt := time.Date(2026, 11, 24, 15, 30, 0, 0, time.FixedZone("UTC+8", 8*3600))
	rec := httptest.NewRecorder()

	WriteTokenResponse(rec, "tok_abc123", 3600, issuedAt)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("expected application/json, got %q", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("expected Cache-Control: no-store, got %q", cc)
	}

	var parsed map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid JSON response: %v", err)
	}
	if parsed["token"] != "tok_abc123" || parsed["access_token"] != "tok_abc123" {
		t.Fatalf("unexpected token fields: %+v", parsed)
	}
	if parsed["expires_in"] != float64(3600) {
		t.Fatalf("unexpected expires_in: %+v", parsed["expires_in"])
	}
	if parsed["issued_at"] != "2026-11-24T07:30:00Z" {
		t.Fatalf("unexpected issued_at: %+v", parsed["issued_at"])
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
			d.ServeV2(rec, req, repo, tc.restPath, domain.AnonymousPrincipal(), baseURL, rt)

			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("expected 401, got %d: %s", rec.Code, rec.Body.String())
			}
			if v := rec.Header().Get("Docker-Distribution-Api-Version"); v != "registry/2.0" {
				t.Fatalf("missing Docker-Distribution-Api-Version header: %q", v)
			}
			wantHeader := BuildBearerChallenge(baseURL, tc.wantScope)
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
	wantNexusHeader := BuildBearerChallenge(baseURL, "repository:docker-hosted/team/app:pull")
	if nexusRec.Code != http.StatusUnauthorized || nexusRec.Header().Get("WWW-Authenticate") != wantNexusHeader {
		t.Fatalf("Nexus Serve 401 challenge mismatch: status=%d header=%q want=%q", nexusRec.Code, nexusRec.Header().Get("WWW-Authenticate"), wantNexusHeader)
	}
}
