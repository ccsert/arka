package httpapi

import (
	"context"
	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/pkg/api"
)

func selectorDTO(v domain.ContentSelector) api.ContentSelector {
	return api.ContentSelector{ID: v.ID.String(), CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt, ContentSelectorInput: api.ContentSelectorInput{Name: v.Name, Description: v.Description, Expression: v.Expression}}
}
func selectorInput(b api.ContentSelectorInput) domain.ContentSelector {
	return domain.ContentSelector{Name: b.Name, Description: b.Description, Expression: b.Expression}
}
func (s *Server) readSelector(ctx context.Context, raw string) (domain.ContentSelector, error) {
	id, err := parseSecurityID(raw, domain.ParseSelectorID)
	if err != nil {
		return domain.ContentSelector{}, err
	}
	store, err := s.kernel.ContentSelectors()
	if err != nil {
		return domain.ContentSelector{}, err
	}
	return store.GetContentSelector(ctx, id)
}
func (s *Server) registerContentSelectors() {
	const path = "/security/content-selectors"
	const cap = domain.CapSelectorManage
	governanceRoute(s, securityOp("listContentSelectors", "GET", path, "List Portable CSEL content selectors", 200), cap, func(ctx context.Context, _ *struct{}) (*securityBody[api.ContentSelectorList], error) {
		store, err := s.kernel.ContentSelectors()
		if err != nil {
			return nil, err
		}
		items, err := store.ListContentSelectors(ctx)
		if err != nil {
			return nil, err
		}
		return &securityBody[api.ContentSelectorList]{Body: api.ContentSelectorList{Items: mapSecurityItems(items, selectorDTO), Total: len(items)}}, nil
	})
	governanceRoute(s, securityOp("createContentSelector", "POST", path, "Create a Portable CSEL selector", 201), cap, func(ctx context.Context, in *securityBody[api.ContentSelectorInput]) (*securityBody[api.ContentSelector], error) {
		v, err := s.kernel.SaveContentSelector(ctx, selectorInput(in.Body))
		return &securityBody[api.ContentSelector]{Body: selectorDTO(v)}, err
	})
	governanceRoute(s, securityOp("getContentSelector", "GET", path+"/{id}", "Get a content selector", 200), cap, func(ctx context.Context, in *GovernancePath) (*securityBody[api.ContentSelector], error) {
		v, err := s.readSelector(ctx, in.ID)
		return &securityBody[api.ContentSelector]{Body: selectorDTO(v)}, err
	})
	governanceRoute(s, securityOp("updateContentSelector", "PUT", path+"/{id}", "Update a content selector", 200), cap, func(ctx context.Context, in *governanceUpdate[api.ContentSelectorInput]) (*securityBody[api.ContentSelector], error) {
		id, err := parseSecurityID(in.ID, domain.ParseSelectorID)
		if err != nil {
			return nil, err
		}
		value := selectorInput(in.Body)
		value.ID = id
		v, err := s.kernel.SaveContentSelector(ctx, value)
		return &securityBody[api.ContentSelector]{Body: selectorDTO(v)}, err
	})
	governanceRoute(s, securityOp("deleteContentSelector", "DELETE", path+"/{id}", "Delete an unreferenced selector", 204), cap, func(ctx context.Context, in *GovernancePath) (*struct{}, error) {
		id, err := parseSecurityID(in.ID, domain.ParseSelectorID)
		if err != nil {
			return nil, err
		}
		store, err := s.kernel.ContentSelectors()
		if err != nil {
			return nil, err
		}
		return nil, store.DeleteContentSelector(ctx, id)
	})
	governanceRoute(s, securityOp("previewContentSelector", "POST", path+"/preview", "Preview visible stored assets matching a selector", 200), cap, func(ctx context.Context, in *securityBody[api.SelectorPreviewRequest]) (*securityBody[api.SelectorPreview], error) {
		id, err := parseSecurityID(in.Body.RepositoryID, domain.ParseRepoID)
		if err != nil {
			return nil, err
		}
		b := in.Body
		if (b.SelectorID == "") == (b.Expression == "") {
			return nil, domain.InvalidInput("supply one of selectorId or expression")
		}
		if b.SelectorID != "" {
			v, err := s.readSelector(ctx, b.SelectorID)
			if err != nil {
				return nil, err
			}
			b.Expression = v.Expression
		}
		v, err := s.kernel.PreviewSelector(ctx, auth.PrincipalFrom(ctx), id, b.Expression)
		if err != nil {
			return nil, err
		}
		items := mapSecurityItems(v.Items, func(a domain.SelectorAsset) api.SelectorPreviewAsset {
			return api.SelectorPreviewAsset{ID: a.ID.String(), Path: a.Path}
		})
		return &securityBody[api.SelectorPreview]{Body: api.SelectorPreview{Items: items, Total: v.Total, TotalExact: v.TotalExact, Scanned: v.Scanned, Truncated: v.Truncated}}, nil
	})
}
