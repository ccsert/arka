package client

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/ccsert/arka/pkg/api"
)

const poolsPath = "/api/v1/storage-pools"
const jobsPath = "/api/v1/jobs"

func (c *Client) Ready(ctx context.Context) (api.ReadinessResponse, error) {
	var out api.ReadinessResponse
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/ready", nil, &out)
	var problem *APIError
	if errors.As(err, &problem) && problem.Readiness != nil {
		out = *problem.Readiness
	}
	return out, err
}

func (c *Client) ListStoragePools(ctx context.Context) (api.StoragePoolList, error) {
	var out api.StoragePoolList
	err := c.doJSON(ctx, http.MethodGet, poolsPath, nil, &out)
	return out, err
}

func (c *Client) CreateStoragePool(ctx context.Context, in api.CreateStoragePoolRequest) (api.StoragePool, error) {
	var out api.StoragePool
	err := c.doJSON(ctx, http.MethodPost, poolsPath, in, &out)
	return out, err
}

func (c *Client) GetStoragePool(ctx context.Context, id string) (api.StoragePool, error) {
	var out api.StoragePool
	err := c.doJSON(ctx, http.MethodGet, poolsPath+"/"+url.PathEscape(id), nil, &out)
	return out, err
}

func (c *Client) UpdateStoragePool(ctx context.Context, id string, in api.UpdateStoragePoolRequest) (api.StoragePool, error) {
	var out api.StoragePool
	err := c.doJSON(ctx, http.MethodPatch, poolsPath+"/"+url.PathEscape(id), in, &out)
	return out, err
}

func (c *Client) DeleteStoragePool(ctx context.Context, id string) error {
	return c.doJSON(ctx, http.MethodDelete, poolsPath+"/"+url.PathEscape(id), nil, nil)
}

func (c *Client) TestStoragePool(ctx context.Context, id string) (api.StoragePoolTestResponse, error) {
	var out api.StoragePoolTestResponse
	err := c.doJSON(ctx, http.MethodPost, poolsPath+"/"+url.PathEscape(id)+"/test", nil, &out)
	return out, err
}

type JobFilter struct {
	Kind, Status, RepoID string
	Limit, Offset        int
}

func (c *Client) ListJobs(ctx context.Context, filter JobFilter) (api.AsyncJobList, error) {
	q := url.Values{}
	if filter.Kind != "" {
		q.Set("kind", filter.Kind)
	}
	if filter.Status != "" {
		q.Set("status", filter.Status)
	}
	if filter.RepoID != "" {
		q.Set("repoId", filter.RepoID)
	}
	if filter.Limit != 0 {
		q.Set("limit", strconv.Itoa(filter.Limit))
	}
	if filter.Offset != 0 {
		q.Set("offset", strconv.Itoa(filter.Offset))
	}
	path := jobsPath
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var out api.AsyncJobList
	err := c.doJSON(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

func (c *Client) EnqueueJob(ctx context.Context, in api.EnqueueJobRequest) (api.AsyncJob, error) {
	var out api.AsyncJob
	err := c.doJSON(ctx, http.MethodPost, jobsPath, in, &out)
	return out, err
}

func (c *Client) GetJob(ctx context.Context, id string) (api.AsyncJob, error) {
	return c.jobAction(ctx, http.MethodGet, id, "")
}

func (c *Client) RetryJob(ctx context.Context, id string) (api.AsyncJob, error) {
	return c.jobAction(ctx, http.MethodPost, id, "/retry")
}

func (c *Client) CancelJob(ctx context.Context, id string) (api.AsyncJob, error) {
	return c.jobAction(ctx, http.MethodPost, id, "/cancel")
}

func (c *Client) jobAction(ctx context.Context, method, id, suffix string) (api.AsyncJob, error) {
	var out api.AsyncJob
	err := c.doJSON(ctx, method, jobsPath+"/"+url.PathEscape(id)+suffix, nil, &out)
	return out, err
}
