package postgres

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
)

func (s *Store) InsertAuditEvent(ctx context.Context, ev domain.AuditEvent) error {
	if ev.ID.IsZero() {
		ev.ID = domain.NewAuditEventID()
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO audit_events (id, actor, action, resource_type, resource_id, outcome, detail, request_id, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8, COALESCE(NULLIF($9::timestamptz, '0001-01-01 00:00:00+00'::timestamptz), NOW()))
	`, ev.ID, ev.Actor, ev.Action, ev.ResourceType, ev.ResourceID, ev.Outcome, ensureJSON(ev.Detail), ev.RequestID, ev.CreatedAt)
	if err != nil {
		return domain.Internal("insert audit event", err)
	}
	return nil
}

func (s *Store) ListAuditEvents(ctx context.Context, limit int, offset int) ([]domain.AuditEvent, int64, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	var total int64
	if err := s.pool.QueryRow(ctx, "SELECT COUNT(*) FROM audit_events").Scan(&total); err != nil {
		return nil, 0, domain.Internal("count audit events", err)
	}

	rows, err := s.pool.Query(ctx, `
		SELECT id, actor, action, resource_type, resource_id, outcome, detail, request_id, created_at
		FROM audit_events
		ORDER BY created_at DESC
		LIMIT $1 OFFSET $2
	`, limit, offset)
	if err != nil {
		return nil, 0, domain.Internal("list audit events", err)
	}
	defer rows.Close()

	var items []domain.AuditEvent
	for rows.Next() {
		var e domain.AuditEvent
		if err := rows.Scan(&e.ID, &e.Actor, &e.Action, &e.ResourceType, &e.ResourceID, &e.Outcome, &e.Detail, &e.RequestID, &e.CreatedAt); err != nil {
			return nil, 0, domain.Internal("scan audit event", err)
		}
		items = append(items, e)
	}
	return items, total, rows.Err()
}
