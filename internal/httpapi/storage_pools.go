package httpapi

import (
	"context"
	"net/http"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

type poolPath struct {
	ID string `path:"id" format:"uuid"`
}

func (p poolPath) parse() (domain.PoolID, error) {
	id, err := domain.ParsePoolID(p.ID)
	if err != nil || id.IsZero() {
		return domain.PoolID{}, domain.InvalidInput("invalid storage pool ID")
	}
	return id, nil
}

type poolOutput struct{ Body api.StoragePool }

func (s *Server) registerStoragePoolRoutes() {
	const path = "/api/v1/storage-pools"
	op := func(id, method, suffix, summary string, status int) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: path + suffix, Summary: summary,
			Tags: []string{"Storage"}, DefaultStatus: status}
	}
	huma.Register(s.humaAPI, op("listStoragePools", http.MethodGet, "", "List configured blob storage pools", http.StatusOK),
		func(ctx context.Context, _ *struct{}) (*struct{ Body api.StoragePoolList }, error) {
			pools, err := s.kernel.ListStoragePoolsWithUsage(ctx, auth.PrincipalFrom(ctx))
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			items := make([]api.StoragePool, 0, len(pools))
			for _, pool := range pools {
				items = append(items, mapStoragePool(pool))
			}
			return &struct{ Body api.StoragePoolList }{Body: api.StoragePoolList{Items: items, Total: len(items)}}, nil
		})
	huma.Register(s.humaAPI, op("createStoragePool", http.MethodPost, "", "Create a storage pool", http.StatusCreated),
		func(ctx context.Context, input *struct{ Body api.CreateStoragePoolRequest }) (*poolOutput, error) {
			b := input.Body
			var authMode *string
			if b.AuthMode != "" {
				authMode = &b.AuthMode
			}
			pool, err := s.kernel.CreateStoragePool(ctx, auth.PrincipalFrom(ctx), core.StoragePoolInput{
				Name: b.Name, Driver: b.Driver, IsDefault: b.IsDefault, Config: core.StoragePoolConfigPatch{
					AuthMode: authMode,
					RootDir:  &b.RootDir, Endpoint: &b.Endpoint, PublicEndpoint: &b.PublicEndpoint, Region: &b.Region,
					Bucket: &b.Bucket, AccessKey: &b.AccessKey, SecretKey: &b.SecretKey, PathStyle: b.PathStyle, AutoCreateBucket: b.AutoCreateBucket,
				},
			})
			return storagePoolOutput(ctx, pool, err)
		})
	huma.Register(s.humaAPI, op("getStoragePool", http.MethodGet, "/{id}", "Get storage pool configuration and usage", http.StatusOK),
		func(ctx context.Context, input *poolPath) (*poolOutput, error) {
			id, err := input.parse()
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			pool, err := s.kernel.GetStoragePoolWithUsage(ctx, auth.PrincipalFrom(ctx), id)
			return storagePoolOutput(ctx, pool, err)
		})
	huma.Register(s.humaAPI, op("updateStoragePool", http.MethodPatch, "/{id}", "Update a storage pool", http.StatusOK),
		func(ctx context.Context, input *struct {
			ID   string `path:"id" format:"uuid"`
			Body api.UpdateStoragePoolRequest
		}) (*poolOutput, error) {
			id, err := (poolPath{ID: input.ID}).parse()
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			b := input.Body
			pool, err := s.kernel.UpdateStoragePool(ctx, auth.PrincipalFrom(ctx), id, core.UpdateStoragePoolInput{
				Name: b.Name, IsDefault: b.IsDefault, Config: core.StoragePoolConfigPatch{
					AuthMode: b.AuthMode,
					RootDir:  b.RootDir, Endpoint: b.Endpoint, PublicEndpoint: b.PublicEndpoint, Region: b.Region,
					Bucket: b.Bucket, AccessKey: b.AccessKey, SecretKey: b.SecretKey, PathStyle: b.PathStyle, AutoCreateBucket: b.AutoCreateBucket,
				},
			})
			return storagePoolOutput(ctx, pool, err)
		})
	huma.Register(s.humaAPI, op("deleteStoragePool", http.MethodDelete, "/{id}", "Delete an unused storage pool", http.StatusNoContent),
		func(ctx context.Context, input *poolPath) (*struct{}, error) {
			id, err := input.parse()
			if err == nil {
				err = s.kernel.DeleteStoragePool(ctx, auth.PrincipalFrom(ctx), id)
			}
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			return &struct{}{}, nil
		})
	huma.Register(s.humaAPI, op("testStoragePool", http.MethodPost, "/{id}/test", "Test storage pool connectivity", http.StatusOK),
		func(ctx context.Context, input *poolPath) (*struct{ Body api.StoragePoolTestResponse }, error) {
			id, err := input.parse()
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			r, err := s.kernel.TestStoragePool(ctx, auth.PrincipalFrom(ctx), id)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			return &struct{ Body api.StoragePoolTestResponse }{Body: api.StoragePoolTestResponse{
				OK: r.OK, Driver: r.Driver, LatencyMs: r.LatencyMs, Message: r.Message,
			}}, nil
		})
}

func storagePoolOutput(ctx context.Context, pool core.StoragePoolView, err error) (*poolOutput, error) {
	if err != nil {
		return nil, toAPIError(ctx, err)
	}
	return &poolOutput{Body: mapStoragePool(pool)}, nil
}

func mapStoragePool(p core.StoragePoolView) api.StoragePool {
	p.Config.Endpoint = publicConfigURL(p.Config.Endpoint)
	p.Config.PublicEndpoint = publicConfigURL(p.Config.PublicEndpoint)
	return api.StoragePool{ID: p.ID.String(), Name: p.Name, Driver: p.Driver, IsDefault: p.IsDefault,
		RepositoryCount: p.Usage.RepositoryCount, BlobCount: p.Usage.BlobCount, TotalBytes: p.Usage.TotalBytes,
		CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt, Config: api.StoragePoolConfigView(p.Config)}
}
