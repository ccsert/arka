package httpapi

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/webhooks"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

func (s *Server) registerWebhookRoutes() {
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "listWebhooks",
		Method:      http.MethodGet,
		Path:        "/api/v1/webhooks",
		Summary:     "List configured event webhooks (admin only)",
		Tags:        []string{"Webhooks"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body api.WebhookList }, error) {
		if err := s.requireWebhookStore(ctx); err != nil {
			return nil, toAPIError(ctx, err)
		}
		list, err := s.enterprise.ListWebhooks(ctx)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		items := make([]api.Webhook, 0, len(list))
		for _, wh := range list {
			items = append(items, mapWebhook(wh))
		}
		return &struct{ Body api.WebhookList }{Body: api.WebhookList{Items: items, Total: len(items)}}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID:   "createWebhook",
		Method:        http.MethodPost,
		Path:          "/api/v1/webhooks",
		Summary:       "Create a domain event webhook subscription (admin only)",
		DefaultStatus: http.StatusCreated,
		Tags:          []string{"Webhooks"},
	}, func(ctx context.Context, input *struct{ Body api.CreateWebhookRequest }) (*struct{ Body api.Webhook }, error) {
		if err := s.requireWebhookStore(ctx); err != nil {
			return nil, toAPIError(ctx, err)
		}
		b := input.Body
		patch, err := s.webhookPatch(api.UpdateWebhookRequest{
			Name: &b.Name, URL: &b.URL, Secret: &b.Secret, Events: &b.Events, RepositoryIDs: &b.RepositoryIDs,
			Formats: &b.Formats, Headers: &b.Headers,
		})
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		created, err := s.enterprise.CreateWebhook(ctx, domain.Webhook{
			Name: *patch.Name, URL: *patch.URL, Events: *patch.Events, Secret: b.Secret,
			Enabled: b.Enabled == nil || *b.Enabled, RepositoryIDs: *patch.RepositoryIDs,
			Formats: *patch.Formats, Headers: b.Headers,
		})
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		en := created.Enabled
		s.recordPrincipalAudit(ctx, "webhook.create", "webhook", created.ID.String(), "success", webhookAuditDetail{
			ResourceName: created.Name, URL: created.URL, Enabled: &en, Events: created.Events,
			ClientIP: auth.ClientIPFrom(ctx), AuthMethod: auth.PrincipalFrom(ctx).AuthMethod,
		})
		return &struct{ Body api.Webhook }{Body: mapWebhook(created)}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "listWebhookEvents", Method: http.MethodGet, Path: "/api/v1/webhooks/events",
		Summary: "List supported webhook event actions (admin only)", Tags: []string{"Webhooks"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body api.WebhookEventCatalogList }, error) {
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		catalog := webhooks.Catalog()
		items := make([]api.WebhookEventCatalogEntry, 0, len(catalog))
		for _, entry := range catalog {
			items = append(items, api.WebhookEventCatalogEntry(entry))
		}
		return &struct{ Body api.WebhookEventCatalogList }{Body: api.WebhookEventCatalogList{Items: items, Total: len(items)}}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "getWebhook", Method: http.MethodGet, Path: "/api/v1/webhooks/{id}",
		Summary: "Get a webhook subscription (admin only)", Tags: []string{"Webhooks"},
	}, func(ctx context.Context, input *struct {
		ID string `path:"id" format:"uuid"`
	}) (*struct{ Body api.Webhook }, error) {
		id, err := s.authorizedWebhookID(ctx, input.ID)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		wh, err := s.enterprise.GetWebhook(ctx, id)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		en := wh.Enabled
		s.recordPrincipalAudit(ctx, "webhook.update", "webhook", wh.ID.String(), "success", webhookAuditDetail{
			ResourceName: wh.Name, URL: wh.URL, Enabled: &en, Events: wh.Events,
			ClientIP: auth.ClientIPFrom(ctx), AuthMethod: auth.PrincipalFrom(ctx).AuthMethod,
		})
		return &struct{ Body api.Webhook }{Body: mapWebhook(wh)}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "updateWebhook", Method: http.MethodPatch, Path: "/api/v1/webhooks/{id}",
		Summary: "Update a webhook subscription (admin only)", Tags: []string{"Webhooks"},
	}, func(ctx context.Context, input *struct {
		ID   string `path:"id" format:"uuid"`
		Body api.UpdateWebhookRequest
	}) (*struct{ Body api.Webhook }, error) {
		id, err := s.authorizedWebhookID(ctx, input.ID)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		patch, err := s.webhookPatch(input.Body)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		wh, err := s.enterprise.UpdateWebhook(ctx, id, patch)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		en := wh.Enabled
		s.recordPrincipalAudit(ctx, "webhook.update", "webhook", wh.ID.String(), "success", webhookAuditDetail{
			ResourceName: wh.Name, URL: wh.URL, Enabled: &en, Events: wh.Events,
			ClientIP: auth.ClientIPFrom(ctx), AuthMethod: auth.PrincipalFrom(ctx).AuthMethod,
		})
		return &struct{ Body api.Webhook }{Body: mapWebhook(wh)}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "testWebhook", Method: http.MethodPost, Path: "/api/v1/webhooks/{id}/test",
		Summary: "Send a webhook test ping (admin only)", Tags: []string{"Webhooks"},
	}, func(ctx context.Context, input *struct {
		ID string `path:"id" format:"uuid"`
	}) (*struct{ Body api.WebhookDelivery }, error) {
		id, err := s.authorizedWebhookID(ctx, input.ID)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		if s.webhooks == nil {
			return nil, toAPIError(ctx, domain.InvalidState("webhook dispatcher not configured"))
		}
		delivery, err := s.webhooks.TestWebhook(ctx, id, auth.PrincipalFrom(ctx).Username)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		return &struct{ Body api.WebhookDelivery }{Body: mapWebhookDelivery(delivery)}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID:   "deleteWebhook",
		Method:        http.MethodDelete,
		Path:          "/api/v1/webhooks/{id}",
		Summary:       "Delete a webhook subscription (admin only)",
		DefaultStatus: http.StatusNoContent,
		Tags:          []string{"Webhooks"},
	}, func(ctx context.Context, input *struct {
		ID string `path:"id" format:"uuid"`
	}) (*struct{}, error) {
		if err := s.requireWebhookStore(ctx); err != nil {
			return nil, toAPIError(ctx, err)
		}
		id, err := domain.ParseWebhookID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid webhook id"))
		}
		if err := s.enterprise.DeleteWebhook(ctx, id); err != nil {
			return nil, toAPIError(ctx, err)
		}
		s.recordPrincipalAudit(ctx, "webhook.delete", "webhook", id.String(), "success", webhookAuditDetail{
			ClientIP: auth.ClientIPFrom(ctx), AuthMethod: auth.PrincipalFrom(ctx).AuthMethod,
		})
		return &struct{}{}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "listWebhookDeliveries",
		Method:      http.MethodGet,
		Path:        "/api/v1/webhooks/{id}/deliveries",
		Summary:     "List recent delivery attempts for a webhook (admin only)",
		Tags:        []string{"Webhooks"},
	}, func(ctx context.Context, input *struct {
		ID    string `path:"id" format:"uuid"`
		Limit int    `query:"limit" default:"50" minimum:"1" maximum:"200"`
	}) (*struct{ Body api.WebhookDeliveryList }, error) {
		if err := s.requireWebhookStore(ctx); err != nil {
			return nil, toAPIError(ctx, err)
		}
		id, err := domain.ParseWebhookID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid webhook id"))
		}
		deliveries, err := s.enterprise.ListWebhookDeliveries(ctx, id, input.Limit)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		items := make([]api.WebhookDelivery, 0, len(deliveries))
		for _, d := range deliveries {
			items = append(items, mapWebhookDelivery(d))
		}
		return &struct{ Body api.WebhookDeliveryList }{Body: api.WebhookDeliveryList{Items: items, Total: len(items)}}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "replayWebhookDelivery",
		Method:      http.MethodPost,
		Path:        "/api/v1/webhook-deliveries/{id}/replay",
		Summary:     "Replay a recorded webhook delivery (admin only)",
		Tags:        []string{"Webhooks"},
	}, func(ctx context.Context, input *struct {
		ID string `path:"id" format:"uuid"`
	}) (*struct{ Body api.WebhookDelivery }, error) {
		if err := s.requireWebhookStore(ctx); err != nil {
			return nil, toAPIError(ctx, err)
		}
		if s.webhooks == nil {
			return nil, toAPIError(ctx, domain.InvalidState("webhook dispatcher not configured"))
		}
		id, err := domain.ParseWebhookDeliveryID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid delivery id"))
		}
		d, err := s.webhooks.ReplayDelivery(ctx, id)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		return &struct{ Body api.WebhookDelivery }{Body: mapWebhookDelivery(d)}, nil
	})

}

func mapWebhook(wh domain.Webhook) api.Webhook {
	evs := wh.Events
	if evs == nil {
		evs = []string{}
	}
	repoIDs := make([]string, 0, len(wh.RepositoryIDs))
	for _, id := range wh.RepositoryIDs {
		repoIDs = append(repoIDs, id.String())
	}
	names := make([]string, 0, len(wh.Headers))
	for key := range wh.Headers {
		names = append(names, key)
	}
	slices.Sort(names)
	return api.Webhook{
		RepositoryIDs: repoIDs,
		Formats:       append([]string{}, wh.Formats...),
		HeaderNames:   names,
		ID:            wh.ID.String(),
		Name:          wh.Name,
		URL:           publicConfigURL(wh.URL),
		HasSecret:     wh.Secret != "",
		Events:        evs,
		Enabled:       wh.Enabled,
		CreatedAt:     wh.CreatedAt,
		UpdatedAt:     wh.UpdatedAt,
	}
}

func mapWebhookDelivery(d domain.WebhookDelivery) api.WebhookDelivery {
	return api.WebhookDelivery{
		ID:           d.ID.String(),
		WebhookID:    d.WebhookID.String(),
		EventAction:  d.EventAction,
		Payload:      d.Payload,
		StatusCode:   d.StatusCode,
		Success:      d.Success,
		ErrorMessage: d.SafeErrorMessage(),
		DurationMs:   d.DurationMs,
		CreatedAt:    d.CreatedAt,
	}
}

func (s *Server) requireWebhookStore(ctx context.Context) error {
	if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
		return err
	}
	if s.enterprise == nil {
		return domain.InvalidState("enterprise store not configured")
	}
	return nil
}

func (s *Server) authorizedWebhookID(ctx context.Context, raw string) (domain.WebhookID, error) {
	if err := s.requireWebhookStore(ctx); err != nil {
		return domain.WebhookID{}, err
	}
	id, err := domain.ParseWebhookID(raw)
	if err != nil {
		return domain.WebhookID{}, domain.InvalidInput("invalid webhook id")
	}
	return id, nil
}

func (s *Server) webhookPatch(in api.UpdateWebhookRequest) (domain.WebhookUpdate, error) {
	patch := domain.WebhookUpdate{
		Name: in.Name, URL: in.URL, Enabled: in.Enabled, Secret: in.Secret,
		Headers: in.Headers, ClearSecret: in.ClearSecret, ClearHeaders: in.ClearHeaders,
	}
	if in.ClearSecret && in.Secret != nil || in.ClearHeaders && in.Headers != nil {
		return patch, domain.InvalidInput("provide either a replacement or a clear flag for each credential")
	}
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if name == "" || strings.ContainsRune(name, 0) {
			return patch, domain.InvalidInput("invalid webhook name")
		}
		patch.Name = &name
	}
	if in.URL != nil {
		validate := func(raw string) error { return webhooks.ValidateURL(raw, false) }
		if s.webhooks != nil {
			validate = s.webhooks.ValidateURL
		}
		if err := validate(*in.URL); err != nil {
			return patch, err
		}
	}
	if in.Events != nil {
		events, err := normalizeWebhookValues(*in.Events, false)
		if err != nil || len(events) == 0 {
			return patch, domain.InvalidInput("provide at least one non-empty webhook event pattern")
		}
		patch.Events = &events
	}
	if in.RepositoryIDs != nil {
		ids := make([]domain.RepoID, 0, len(*in.RepositoryIDs))
		for _, value := range *in.RepositoryIDs {
			id, err := domain.ParseRepoID(value)
			if err != nil || id.IsZero() {
				return patch, domain.InvalidInput("invalid webhook repository id")
			}
			ids = append(ids, id)
		}
		patch.RepositoryIDs = &ids
	}
	if in.Formats != nil {
		formats, err := normalizeWebhookValues(*in.Formats, true)
		if err != nil {
			return patch, domain.InvalidInput("webhook formats must be non-empty strings")
		}
		patch.Formats = &formats
	}
	if in.Headers != nil {
		if err := webhooks.ValidateHeaders(*in.Headers); err != nil {
			return patch, err
		}
	}
	if in.Secret != nil && strings.ContainsRune(*in.Secret, 0) {
		return patch, domain.InvalidInput("invalid webhook secret")
	}
	return patch, nil
}

func normalizeWebhookValues(values []string, lowercase bool) ([]string, error) {
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || strings.ContainsRune(value, 0) {
			return nil, domain.InvalidInput("invalid webhook subscription value")
		}
		if lowercase {
			value = strings.ToLower(value)
		}
		out = append(out, value)
	}
	return out, nil
}
