package client_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestGeneratedClientRoutesAndDTOs(t *testing.T) {
	ctx := t.Context()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Errorf("Authorization = %q", got)
		}
		switch r.Method + " " + r.URL.EscapedPath() {
		case "GET /api/v1/repositories/repo%2Fa%20%3F%23%252F/assets":
			q := r.URL.Query()
			if q.Get("prefix") != "path/with + space" || q.Get("limit") != "5" || q.Get("offset") != "0" {
				t.Errorf("query = %v", q)
			}
			io.WriteString(w, `{"items":[{"path":"path/test","sizeBytes":3}],"total":1}`)
		case "PATCH /api/v1/repositories/repo%2Fa%20%3F%23%252F":
			if ct := r.Header.Get("Content-Type"); ct != "application/json" {
				t.Errorf("Content-Type = %q", ct)
			}
			var request api.UpdateRepositoryRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Online == nil || *request.Online {
				t.Errorf("request = %+v, %v", request, err)
			}
			io.WriteString(w, `{"id":"repo-a","name":"patched"}`)
		case "DELETE /api/v1/repositories/repo%2Fa%20%3F%23%252F/assets":
			if r.URL.Query().Get("path") != "file#part" {
				t.Errorf("query = %v", r.URL.Query())
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected route %s %s", r.Method, r.RequestURI)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	c := client.New(server.URL+"/", "test-token")
	const id = "repo/a ?#%2F"
	out, err := c.ListRepositoryAssets(ctx, id, &client.ListRepositoryAssetsParams{
		Prefix: new("path/with + space"), Limit: new(5), Offset: new(0),
	})
	if err != nil || out.Total != 1 || len(out.Items) != 1 || out.Items[0].Path != "path/test" {
		t.Fatalf("assets = %+v, %v", out, err)
	}
	repo, err := c.UpdateRepository(ctx, id, api.UpdateRepositoryRequest{Online: new(false)})
	if err != nil || repo.Name != "patched" {
		t.Fatalf("repository = %+v, %v", repo, err)
	}
	if err := c.DeleteRepositoryAsset(ctx, id, &client.DeleteRepositoryAssetParams{Path: "file#part"}); err != nil {
		t.Fatal(err)
	}
}

func TestOperationDispatchAndProblemDetails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.EscapedPath() {
		case "GET /api/v1/repositories/repo%2Fa":
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"title":"Forbidden","status":403,"code":"forbidden","detail":"grant required","requestId":"req-123"}`)
		case "PUT /api/v1/teams/team%2Fid/members/user%3Fid":
			w.WriteHeader(http.StatusNoContent)
		case "POST /api/v1/users":
			body, _ := io.ReadAll(r.Body)
			if string(body) != `{"username":"example"}` {
				t.Errorf("raw request = %s", body)
			}
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, `{"id":"created"}`)
		default:
			t.Errorf("unexpected dispatch %s %s", r.Method, r.RequestURI)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	c := client.New(server.URL, "")
	ctx := t.Context()
	raw, status, err := c.DoOperation(ctx, "getRepository", map[string]string{"id": "repo/a"}, nil, nil)
	var problem *client.APIError
	if status != http.StatusForbidden || !errors.As(err, &problem) || problem.Status != 403 || problem.Code != "forbidden" ||
		problem.Detail != "grant required" || problem.RequestID != "req-123" || !json.Valid(raw) {
		t.Fatalf("problem = %s, %d, %v", raw, status, err)
	}
	raw, status, err = c.DoOperation(ctx, "addTeamMember", map[string]string{"userId": "user?id", "id": "team/id"}, nil, nil)
	if err != nil || status != 204 || len(raw) != 0 {
		t.Fatalf("addTeamMember = %s, %d, %v", raw, status, err)
	}
	raw, status, err = c.DoOperation(ctx, "createUser", nil, nil, strings.NewReader(`{"username":"example"}`))
	if err != nil || status != 201 || string(raw) != `{"id":"created"}` {
		t.Fatalf("createUser = %s, %d, %v", raw, status, err)
	}

	for _, tc := range []struct {
		id   string
		path map[string]string
		want string
	}{
		{"missingOperation", nil, "unknown"},
		{"getRepository", nil, "requires path"},
		{"getRepository", map[string]string{"id": "", "extra": "extra"}, "requires path"},
		{"getRepository", map[string]string{"id": "id", "extra": "extra"}, "unexpected path"},
		{"deleteRepositoryAsset", map[string]string{"id": "id"}, "requires query"},
		{"createUser", nil, "requires a JSON request body"},
	} {
		t.Run(tc.id+"/"+tc.want, func(t *testing.T) {
			_, status, err := c.DoOperation(t.Context(), tc.id, tc.path, url.Values{}, nil)
			if status != 0 || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("validation = %d, %v", status, err)
			}
		})
	}
}

func TestReadinessReturnsReportAnd503Error(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/ready" {
			t.Errorf("path = %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		io.WriteString(w, `{"status":503,"code":"unavailable","detail":"database not ready","requestId":"ready-123","readiness":{"status":"not_ready","checks":[{"name":"postgres","status":"error"}]}}`)
	}))
	defer server.Close()
	c := client.New(server.URL, "")
	for _, method := range []func(context.Context) (api.ReadinessResponse, error){c.GetReadiness, c.Ready} {
		out, err := method(t.Context())
		var problem *client.APIError
		if !errors.As(err, &problem) || problem.Status != 503 || problem.RequestID != "ready-123" {
			t.Fatalf("error = %v", err)
		}
		if out.Status != "not_ready" || len(out.Checks) != 1 || out.Checks[0].Name != "postgres" {
			t.Fatalf("readiness = %+v", out)
		}
	}
}

func TestSignedJSONBytesSurviveMarshaling(t *testing.T) {
	const signed = "{ \n \"example\" : 1 }"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request api.AttachAssetSignatureRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if request.PayloadBase64 != base64.StdEncoding.EncodeToString([]byte(signed)) || len(request.Payload) != 0 {
			t.Errorf("request lost its exact signed payload: %+v", request)
		}
		w.WriteHeader(http.StatusCreated)
		io.WriteString(w, `{"id":"sig"}`)
	}))
	defer server.Close()
	c := client.New(server.URL, "")
	out, err := c.AttachAssetSignature(t.Context(), "repo", api.AttachAssetSignatureRequest{Payload: json.RawMessage(signed)})
	if err != nil || out.ID != "sig" {
		t.Fatalf("signature = %+v, %v", out, err)
	}
}
