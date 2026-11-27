package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
)

type AuditQueryParams struct {
	Query   string `query:"q" doc:"Search across actor, action, resource type/id, and request id"`
	Outcome string `query:"outcome" doc:"Filter by event outcome (e.g. success, denied, failure)"`
	Actor   string `query:"actor" doc:"Filter by actor username"`
	Action  string `query:"action" doc:"Filter by audit action"`
	From    string `query:"from" doc:"Inclusive lower timestamp bound (RFC3339 or YYYY-MM-DD)"`
	To      string `query:"to" doc:"Inclusive upper timestamp bound (RFC3339 or YYYY-MM-DD)"`
}

type auditListOutput struct {
	NextCursor string `header:"X-Next-Cursor" doc:"Cursor for the next older page, when available"`
	Body       api.AuditEventList
}

func auditCursor(event domain.AuditEvent) string {
	return base64.RawURLEncoding.EncodeToString([]byte(event.CreatedAt.UTC().Format(time.RFC3339Nano) + "|" + event.ID.String()))
}

func parseAuditCursor(cursor string) (time.Time, domain.AuditEventID, error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	stamp, key, ok := strings.Cut(string(raw), "|")
	t, timeErr := time.Parse(time.RFC3339Nano, stamp)
	id, idErr := uuid.Parse(key)
	if err != nil || !ok || timeErr != nil || t.IsZero() || idErr != nil {
		return time.Time{}, domain.AuditEventID{}, domain.InvalidInput("invalid audit cursor")
	}
	return t, domain.AuditEventID{UUID: id}, nil
}

func (s *Server) registerAuditRoutes() {
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "listAuditEvents",
		Method:      http.MethodGet,
		Path:        "/api/v1/audits",
		Summary:     "List audit events with optional server-side filters (admin only)",
		Tags:        []string{"System"},
	}, func(ctx context.Context, input *struct {
		AuditQueryParams
		Limit  int    `query:"limit" default:"50" minimum:"1" maximum:"200"`
		Cursor string `query:"cursor" maxLength:"160" doc:"Continue from the X-Next-Cursor response header"`
		Offset int    `query:"offset" default:"0" minimum:"0"`
	}) (*auditListOutput, error) {
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		filter, err := buildAuditFilter(input.AuditQueryParams, input.Limit, input.Offset)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		var evs []domain.AuditEvent
		var total int64
		filter.Limit++ // One lookahead row determines whether another page exists.
		if input.Cursor == "" {
			evs, total, err = s.kernel.Store().QueryAuditEvents(ctx, filter)
		} else {
			if input.Offset != 0 {
				return nil, toAPIError(ctx, domain.InvalidInput("cursor and offset cannot be combined"))
			}
			before, id, errParse := parseAuditCursor(input.Cursor)
			if errParse != nil {
				return nil, toAPIError(ctx, errParse)
			}
			pager, ok := s.kernel.Store().(interface {
				AuditEventsBefore(context.Context, domain.AuditEventFilter, time.Time, domain.AuditEventID) ([]domain.AuditEvent, int64, error)
			})
			if !ok {
				return nil, toAPIError(ctx, domain.InvalidState("audit cursor unavailable"))
			}
			evs, total, err = pager.AuditEventsBefore(ctx, filter, before, id)
		}
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		var next string
		if len(evs) > input.Limit {
			evs = evs[:input.Limit]
			next = auditCursor(evs[len(evs)-1])
		}
		return &auditListOutput{NextCursor: next,
			Body: api.AuditEventList{Items: mapAuditEvents(evs), Total: total},
		}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "exportAuditEvents",
		Method:      http.MethodGet,
		Path:        "/api/v1/audits/export",
		Summary:     "Export filtered audit events as CSV or JSON (admin only)",
		Tags:        []string{"System"},
	}, func(ctx context.Context, input *struct {
		AuditQueryParams
		Format string `query:"format" default:"csv" enum:"csv,json" doc:"Export format (csv or json)"`
		Limit  int    `query:"limit" default:"1000" minimum:"1" maximum:"5000"`
	}) (*struct{ Body api.AuditExportResponse }, error) {
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		filter, err := buildAuditFilter(input.AuditQueryParams, input.Limit, 0)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		var evs []domain.AuditEvent
		if exporter, ok := s.kernel.Store().(interface {
			ExportAuditEvents(context.Context, domain.AuditEventFilter) ([]domain.AuditEvent, error)
		}); ok {
			evs, err = exporter.ExportAuditEvents(ctx, filter)
		} else {
			evs, _, err = s.kernel.Store().QueryAuditEvents(ctx, filter)
		}
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		items := mapAuditEvents(evs)
		stamp := time.Now().UTC().Format("20060102-150405")
		if input.Format == "json" {
			raw, err := json.MarshalIndent(api.AuditEventList{Items: items, Total: int64(len(items))}, "", "  ")
			if err != nil {
				return nil, toAPIError(ctx, domain.Internal("marshal audit export", err))
			}
			return &struct{ Body api.AuditExportResponse }{
				Body: api.AuditExportResponse{
					Format:      "json",
					Filename:    "arka-audits-" + stamp + ".json",
					ContentType: "application/json",
					Count:       len(items),
					Content:     string(raw),
				},
			}, nil
		}

		var buf bytes.Buffer
		w := csv.NewWriter(&buf)
		_ = w.Write([]string{"id", "created_at", "actor", "action", "resource_type", "resource_id", "outcome", "request_id", "detail"})
		for _, e := range items {
			_ = w.Write([]string{
				e.ID,
				e.CreatedAt.UTC().Format(time.RFC3339),
				e.Actor,
				e.Action,
				e.ResourceType,
				e.ResourceID,
				e.Outcome,
				e.RequestID,
				string(e.Detail),
			})
		}
		w.Flush()
		if err := w.Error(); err != nil {
			return nil, toAPIError(ctx, domain.Internal("encode audit csv", err))
		}
		return &struct{ Body api.AuditExportResponse }{
			Body: api.AuditExportResponse{
				Format:      "csv",
				Filename:    "arka-audits-" + stamp + ".csv",
				ContentType: "text/csv;charset=utf-8",
				Count:       len(items),
				Content:     buf.String(),
			},
		}, nil
	})
}

func buildAuditFilter(params AuditQueryParams, limit, offset int) (domain.AuditEventFilter, error) {
	from, err := parseAuditTimeBound(params.From, false)
	if err != nil {
		return domain.AuditEventFilter{}, domain.InvalidInput("invalid 'from' timestamp: use RFC3339 or YYYY-MM-DD")
	}
	to, err := parseAuditTimeBound(params.To, true)
	if err != nil {
		return domain.AuditEventFilter{}, domain.InvalidInput("invalid 'to' timestamp: use RFC3339 or YYYY-MM-DD")
	}
	if from != nil && to != nil && from.After(*to) {
		return domain.AuditEventFilter{}, domain.InvalidInput("'from' timestamp must not be after 'to'")
	}
	return domain.AuditEventFilter{
		Query:   strings.TrimSpace(params.Query),
		Outcome: strings.TrimSpace(params.Outcome),
		Actor:   strings.TrimSpace(params.Actor),
		Action:  strings.TrimSpace(params.Action),
		From:    from,
		To:      to,
		Limit:   limit,
		Offset:  offset,
	}, nil
}

func parseAuditTimeBound(raw string, endOfDay bool) (*time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		u := t.UTC()
		return &u, nil
	}
	if t, err := time.Parse("2006-01-02", raw); err == nil {
		u := t.UTC()
		if endOfDay {
			u = u.Add(24*time.Hour - time.Nanosecond)
		}
		return &u, nil
	}
	return nil, domain.InvalidInput("invalid timestamp")
}

func mapAuditEvents(evs []domain.AuditEvent) []api.AuditEvent {
	items := make([]api.AuditEvent, 0, len(evs))
	for _, e := range evs {
		items = append(items, api.AuditEvent{
			ID:           e.ID.String(),
			Actor:        e.Actor,
			Action:       e.Action,
			ResourceType: e.ResourceType,
			ResourceID:   e.ResourceID,
			Outcome:      e.Outcome,
			Detail:       e.Detail,
			RequestID:    e.RequestID,
			CreatedAt:    e.CreatedAt,
		})
	}
	return items
}
