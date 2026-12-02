package postgres

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/jackc/pgx/v5/pgconn"
)

type rowExecer interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

func (s *Store) InsertAuditEvent(ctx context.Context, ev domain.AuditEvent) error {
	writer := rowExecer(s.pool)
	if p, ok := ctx.Value(publicationKey{}).(publication); ok && p.store == s {
		writer = p.tx
	}
	return insertAuditEvent(ctx, writer, ev)
}

func insertAuditEvent(ctx context.Context, writer rowExecer, ev domain.AuditEvent) error {
	if ev.ID.IsZero() {
		ev.ID = domain.NewAuditEventID()
	}
	_, err := writer.Exec(ctx, `
		INSERT INTO audit_events (id, actor, action, resource_type, resource_id, outcome, detail, request_id, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8, COALESCE(NULLIF($9::timestamptz, '0001-01-01 00:00:00+00'::timestamptz), NOW()))
	`, ev.ID, ev.Actor, ev.Action, ev.ResourceType, ev.ResourceID, ev.Outcome, ensureJSON(ev.Detail), ev.RequestID, ev.CreatedAt)
	if err != nil {
		return domain.Internal("insert audit event", err)
	}
	return nil
}

func (s *Store) ListAuditEvents(ctx context.Context, limit int, offset int) ([]domain.AuditEvent, int64, error) {
	return s.QueryAuditEvents(ctx, domain.AuditEventFilter{Limit: limit, Offset: offset})
}

func (s *Store) QueryAuditEvents(ctx context.Context, filter domain.AuditEventFilter) ([]domain.AuditEvent, int64, error) {
	return s.queryAuditEvents(ctx, filter, true, time.Time{}, domain.AuditEventID{})
}

func (s *Store) ExportAuditEvents(ctx context.Context, filter domain.AuditEventFilter) ([]domain.AuditEvent, error) {
	items, _, err := s.queryAuditEvents(ctx, filter, false, time.Time{}, domain.AuditEventID{})
	return items, err
}

func (s *Store) AuditEventsBefore(ctx context.Context, f domain.AuditEventFilter, before time.Time, id domain.AuditEventID) ([]domain.AuditEvent, int64, error) {
	return s.queryAuditEvents(ctx, f, true, before, id)
}

func (s *Store) queryAuditEvents(ctx context.Context, filter domain.AuditEventFilter, count bool, before time.Time, id domain.AuditEventID) ([]domain.AuditEvent, int64, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 5000 {
		limit = 5000
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}

	var clauses []string
	var args []any
	addArg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}

	if q := strings.TrimSpace(filter.Query); q != "" {
		p := addArg("%" + treeLikeEscape.Replace(q) + "%")
		clauses = append(clauses, "(actor || chr(31) || action || chr(31) || resource_type || chr(31) || resource_id || chr(31) || request_id) ILIKE "+p)
		clauses = append(clauses, fmt.Sprintf("(actor ILIKE %s OR action ILIKE %s OR resource_type ILIKE %s OR resource_id ILIKE %s OR request_id ILIKE %s)", p, p, p, p, p))
	}
	if outcome := strings.TrimSpace(filter.Outcome); outcome != "" {
		p := addArg(strings.ToLower(outcome))
		clauses = append(clauses, fmt.Sprintf("LOWER(outcome) = %s", p))
	}
	if actor := strings.TrimSpace(filter.Actor); actor != "" {
		p := addArg("%" + treeLikeEscape.Replace(actor) + "%")
		clauses = append(clauses, fmt.Sprintf("actor ILIKE %s", p))
	}
	if action := strings.TrimSpace(filter.Action); action != "" {
		p := addArg("%" + treeLikeEscape.Replace(action) + "%")
		clauses = append(clauses, fmt.Sprintf("action ILIKE %s", p))
	}
	if filter.From != nil {
		p := addArg(*filter.From)
		clauses = append(clauses, fmt.Sprintf("created_at >= %s", p))
	}
	if filter.To != nil {
		p := addArg(*filter.To)
		clauses = append(clauses, fmt.Sprintf("created_at <= %s", p))
	}

	where := ""
	if len(clauses) > 0 {
		where = " WHERE " + strings.Join(clauses, " AND ")
	}

	var total int64
	if count {
		if err := s.pool.QueryRow(ctx, "SELECT COUNT(*) FROM audit_events"+where, args...).Scan(&total); err != nil {
			return nil, 0, domain.Internal("count audit events", err)
		}
	}
	if !before.IsZero() {
		clauses = append(clauses, "(created_at,id) < ("+addArg(before)+","+addArg(id)+")")
		where = " WHERE " + strings.Join(clauses, " AND ")
	}
	limitPlaceholder := addArg(limit)
	offsetPlaceholder := addArg(offset)
	rows, err := s.pool.Query(ctx, `
		SELECT id, actor, action, resource_type, resource_id, outcome, detail, request_id, created_at
		FROM audit_events`+where+`
		ORDER BY created_at DESC, id DESC
		LIMIT `+limitPlaceholder+` OFFSET `+offsetPlaceholder, args...)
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
