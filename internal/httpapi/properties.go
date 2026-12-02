package httpapi

import (
	"context"
	"net/http"
	"slices"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

const assetPropertiesPath = "/api/v1/repositories/{id}/assets/{assetId}/properties"

type emptyPropertyQueryKey struct{}

// Huma treats an empty first query value as an omitted optional parameter.
func checkEmptyPropertyQuery(ctx huma.Context, next func(huma.Context)) {
	u := ctx.URL()
	if slices.Contains(u.Query()["property"], "") {
		ctx = huma.WithValue(ctx, emptyPropertyQueryKey{}, true)
	}
	next(ctx)
}

func parsePropertyQuery(ctx context.Context, values []string) ([]domain.PropertyEntry, error) {
	if ctx.Value(emptyPropertyQueryKey{}) == true {
		return nil, domain.InvalidInput("property filters must use key=value")
	}
	return domain.ParsePropertyFilters(values)
}

type propertyListOutput struct{ Body api.PropertyList }

func (s *Server) registerAssetPropertyRoutes() {
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "getAssetProperties", Method: http.MethodGet, Path: assetPropertiesPath,
		Summary: "Get custom asset properties", Tags: []string{"Artifacts"},
	}, s.getAssetProperties)
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "setAssetProperties", Method: http.MethodPut, Path: assetPropertiesPath,
		Summary: "Merge or replace custom asset properties", Tags: []string{"Artifacts"},
	}, s.setAssetProperties)
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "deleteAssetProperty", Method: http.MethodDelete, Path: assetPropertiesPath + "/{key}",
		Summary: "Delete a custom asset property", Tags: []string{"Artifacts"},
	}, s.deleteAssetProperty)
}

func assetPropertyIDs(in api.AssetPropertyInput) (domain.RepoID, domain.AssetID, error) {
	repo, err := parseBuildRepoID(in.ID)
	if err != nil {
		return repo, domain.AssetID{}, err
	}
	asset, err := domain.ParseAssetID(in.AssetID)
	if err != nil || asset.IsZero() {
		return repo, asset, domain.InvalidInput("invalid asset ID")
	}
	return repo, asset, nil
}

func (s *Server) getAssetProperties(ctx context.Context, in *api.AssetPropertyInput) (*propertyListOutput, error) {
	repo, asset, err := assetPropertyIDs(*in)
	if err != nil {
		return nil, toAPIError(ctx, err)
	}
	entries, err := s.kernel.GetAssetProperties(ctx, auth.PrincipalFrom(ctx), repo, asset)
	if err != nil {
		return nil, toAPIError(ctx, err)
	}
	return &propertyListOutput{Body: api.PropertyList{Items: mapProperties(entries), Total: len(entries)}}, nil
}

func (s *Server) setAssetProperties(ctx context.Context, in *api.SetAssetPropertiesInput) (*propertyListOutput, error) {
	repo, asset, err := assetPropertyIDs(in.AssetPropertyInput)
	if err != nil {
		return nil, toAPIError(ctx, err)
	}
	entries, err := s.kernel.SetAssetProperties(ctx, auth.PrincipalFrom(ctx), repo, asset, inputProperties(in.Body.Properties), in.Body.Mode)
	if err != nil {
		return nil, toAPIError(ctx, err)
	}
	return &propertyListOutput{Body: api.PropertyList{Items: mapProperties(entries), Total: len(entries)}}, nil
}

func (s *Server) deleteAssetProperty(ctx context.Context, in *api.DeleteAssetPropertyInput) (*struct{}, error) {
	repo, asset, err := assetPropertyIDs(in.AssetPropertyInput)
	if err == nil {
		err = s.kernel.RemoveAssetProperty(ctx, auth.PrincipalFrom(ctx), repo, asset, in.Key)
	}
	if err != nil {
		return nil, toAPIError(ctx, err)
	}
	return nil, nil
}

func mapProperties(entries []domain.PropertyEntry) []api.PropertyEntry {
	items := make([]api.PropertyEntry, 0, len(entries))
	for _, e := range entries {
		items = append(items, api.PropertyEntry(e))
	}
	return items
}

func inputProperties(entries []api.PropertyEntry) []domain.PropertyEntry {
	items := make([]domain.PropertyEntry, 0, len(entries))
	for _, e := range entries {
		items = append(items, domain.PropertyEntry(e))
	}
	return items
}
