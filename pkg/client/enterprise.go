package client

import (
	"context"
	"net/http"
	"net/url"

	"github.com/ccsert/arka/pkg/api"
)

func (c *Client) ProvisionFromMigrationSource(ctx context.Context, sourceID string, req api.ProvisionFromSourceRequest) (api.ProvisionFromSourceResponse, error) {
	var out api.ProvisionFromSourceResponse
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/migrations/sources/"+url.PathEscape(sourceID)+"/provision", req, &out)
	return out, err
}

func (c *Client) ResumeMigrationJob(ctx context.Context, jobID string) (api.MigrationJob, error) {
	var out api.MigrationJob
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/migrations/jobs/"+url.PathEscape(jobID)+"/resume", nil, &out)
	return out, err
}

func (c *Client) PromoteRepository(ctx context.Context, repoID string) (api.Repository, error) {
	var out api.Repository
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/repositories/"+url.PathEscape(repoID)+"/promote", nil, &out)
	return out, err
}

func (c *Client) ListWebhooks(ctx context.Context) (api.WebhookList, error) {
	var out api.WebhookList
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/webhooks", nil, &out)
	return out, err
}

func (c *Client) CreateWebhook(ctx context.Context, req api.CreateWebhookRequest) (api.Webhook, error) {
	var out api.Webhook
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/webhooks", req, &out)
	return out, err
}

func (c *Client) DeleteWebhook(ctx context.Context, id string) error {
	return c.doJSON(ctx, http.MethodDelete, "/api/v1/webhooks/"+url.PathEscape(id), nil, nil)
}

func (c *Client) RunBlobGC(ctx context.Context, dryRun bool, limit int) (api.BlobGCResult, error) {
	var out api.BlobGCResult
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/storage/gc", api.BlobGCRequest{DryRun: dryRun, Limit: limit}, &out)
	return out, err
}

func (c *Client) UpsertRetentionPolicy(ctx context.Context, repoID string, req api.UpsertRetentionPolicyRequest) (api.RetentionPolicy, error) {
	var out api.RetentionPolicy
	err := c.doJSON(ctx, http.MethodPut, "/api/v1/repositories/"+url.PathEscape(repoID)+"/retention", req, &out)
	return out, err
}

func (c *Client) RunRetention(ctx context.Context, repoID string, dryRun bool) (api.RetentionRunResult, error) {
	var out api.RetentionRunResult
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/repositories/"+url.PathEscape(repoID)+"/retention/run", api.RetentionRunRequest{DryRun: dryRun}, &out)
	return out, err
}

func (c *Client) UpsertOIDCProvider(ctx context.Context, req api.UpsertOIDCProviderRequest) (api.OIDCProvider, error) {
	var out api.OIDCProvider
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/auth/oidc/providers", req, &out)
	return out, err
}

func (c *Client) GetObservabilityStatus(ctx context.Context) (api.ObservabilityStatus, error) {
	var out api.ObservabilityStatus
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/observability/status", nil, &out)
	return out, err
}
