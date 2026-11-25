package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ccsert/arka/pkg/api"
)

// Client is the strongly-typed Go HTTP client sharing pkg/api DTOs directly with the Arka server.
type Client struct {
	BaseURL    string
	Token      string
	HTTPClient *http.Client
}

func New(baseURL, token string) *Client {
	return &Client{
		BaseURL:    strings.TrimRight(baseURL, "/"),
		Token:      token,
		HTTPClient: &http.Client{Timeout: 60 * time.Second},
	}
}

// APIError retains the server's structured problem response.
type APIError struct{ api.ProblemError }

func (e *APIError) Error() string {
	return fmt.Sprintf("HTTP %d (%s): %s [requestId=%s]", e.Status, e.Code, e.Detail, e.RequestID)
}

func (c *Client) doJSON(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		var prob api.ProblemError
		if decErr := json.NewDecoder(resp.Body).Decode(&prob); decErr == nil && prob.Detail != "" {
			return &APIError{prob}
		}
		return fmt.Errorf("HTTP %d from %s %s", resp.StatusCode, method, path)
	}
	if out == nil || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (c *Client) Health(ctx context.Context) (api.HealthResponse, error) {
	var out api.HealthResponse
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/health", nil, &out)
	return out, err
}

func (c *Client) Overview(ctx context.Context) (api.OverviewStats, error) {
	var out api.OverviewStats
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/overview", nil, &out)
	return out, err
}

func (c *Client) Login(ctx context.Context, username, password string) (api.LoginResponse, error) {
	var out api.LoginResponse
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/auth/login", api.LoginRequest{
		Username: username,
		Password: password,
	}, &out)
	return out, err
}

func (c *Client) ListFormats(ctx context.Context) (api.FormatList, error) {
	var out api.FormatList
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/formats", nil, &out)
	return out, err
}

func (c *Client) ListRepositories(ctx context.Context, format, repoType string) (api.RepositoryList, error) {
	q := url.Values{}
	if format != "" {
		q.Set("format", format)
	}
	if repoType != "" {
		q.Set("type", repoType)
	}
	path := "/api/v1/repositories"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var out api.RepositoryList
	err := c.doJSON(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

func (c *Client) CreateRepository(ctx context.Context, req api.CreateRepositoryRequest) (api.Repository, error) {
	var out api.Repository
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/repositories", req, &out)
	return out, err
}

func (c *Client) DeleteRepository(ctx context.Context, id string) error {
	return c.doJSON(ctx, http.MethodDelete, "/api/v1/repositories/"+url.PathEscape(id), nil, nil)
}

func (c *Client) RepositorySnippets(ctx context.Context, id string) (api.ClientSnippetList, error) {
	var out api.ClientSnippetList
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/repositories/"+url.PathEscape(id)+"/snippets", nil, &out)
	return out, err
}

func (c *Client) ListAssets(ctx context.Context, repoID, prefix string, limit int) (api.AssetList, error) {
	q := url.Values{}
	if prefix != "" {
		q.Set("prefix", prefix)
	}
	if limit > 0 {
		q.Set("limit", fmt.Sprintf("%d", limit))
	}
	var out api.AssetList
	path := "/api/v1/repositories/" + url.PathEscape(repoID) + "/assets"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	err := c.doJSON(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

// UploadAsset pushes bytes directly through the Nexus-compatible /repository/{repo}/{path} data plane.
func (c *Client) UploadAsset(ctx context.Context, repoName, relPath string, body io.Reader, contentType string) error {
	endpoint := fmt.Sprintf("%s/repository/%s/%s", c.BaseURL, url.PathEscape(repoName), strings.TrimLeft(relPath, "/"))
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, endpoint, body)
	if err != nil {
		return err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("upload failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}

func (c *Client) ListMigrationSources(ctx context.Context) (api.MigrationSourceList, error) {
	var out api.MigrationSourceList
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/migrations/sources", nil, &out)
	return out, err
}

func (c *Client) CreateMigrationSource(ctx context.Context, req api.CreateMigrationSourceRequest) (api.MigrationSource, error) {
	var out api.MigrationSource
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/migrations/sources", req, &out)
	return out, err
}

func (c *Client) DiscoverMigrationSource(ctx context.Context, sourceID string) (api.RemoteRepositoryList, error) {
	var out api.RemoteRepositoryList
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/migrations/sources/"+url.PathEscape(sourceID)+"/repositories", nil, &out)
	return out, err
}

func (c *Client) StartMigrationJob(ctx context.Context, req api.StartMigrationJobRequest) (api.MigrationJob, error) {
	var out api.MigrationJob
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/migrations/jobs", req, &out)
	return out, err
}

func (c *Client) ListMigrationJobs(ctx context.Context) (api.MigrationJobList, error) {
	var out api.MigrationJobList
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/migrations/jobs", nil, &out)
	return out, err
}
