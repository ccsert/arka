package postgres

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/ccsert/arka/internal/domain"
	"github.com/jackc/pgx/v5"
)

const webhookColumns = "id, name, url, secret, events, enabled, repository_ids, formats, headers, target_version, created_at, updated_at"

func (s *Store) CreateWebhook(ctx context.Context, wh domain.Webhook) (domain.Webhook, error) {
	if wh.ID.IsZero() {
		wh.ID = domain.NewWebhookID()
	}
	headers, err := s.sealWebhookHeaders(wh.ID, wh.Headers)
	if err != nil {
		return domain.Webhook{}, err
	}
	return s.scanWebhook(s.pool.QueryRow(ctx, `
  INSERT INTO webhooks (id, name, url, secret, events, enabled, repository_ids, formats, headers)
  VALUES ($1, $2, $3, $4, coalesce($5::text[], '{}'), $6, coalesce($7::uuid[], '{}'), coalesce($8::text[], '{}'), $9)
  RETURNING `+webhookColumns, wh.ID, wh.Name, wh.URL, s.seal(webhookSecret, wh.ID.String(), wh.Secret),
		wh.Events, wh.Enabled, wh.RepositoryIDs, wh.Formats, headers))
}

func (s *Store) GetWebhook(ctx context.Context, id domain.WebhookID) (domain.Webhook, error) {
	return s.scanWebhook(s.pool.QueryRow(ctx, "SELECT "+webhookColumns+" FROM webhooks WHERE id = $1", id))
}

func (s *Store) UpdateWebhook(ctx context.Context, id domain.WebhookID, patch domain.WebhookUpdate) (domain.Webhook, error) {
	var secret, headers *string
	if patch.ClearSecret {
		secret = new("")
	} else if patch.Secret != nil {
		secret = new(s.seal(webhookSecret, id.String(), *patch.Secret))
	}
	if patch.ClearHeaders {
		headers = new("")
	} else if patch.Headers != nil {
		sealed, err := s.sealWebhookHeaders(id, *patch.Headers)
		if err != nil {
			return domain.Webhook{}, err
		}
		headers = &sealed
	}

	// A provided empty or nil slice clears its scope. Omitted values preserve the
	// current row, including credentials encrypted by another writer.
	if patch.RepositoryIDs != nil && *patch.RepositoryIDs == nil {
		patch.RepositoryIDs = new([]domain.RepoID{})
	}
	if patch.Formats != nil && *patch.Formats == nil {
		patch.Formats = new([]string{})
	}
	if patch.Events != nil && *patch.Events == nil {
		patch.Events = new([]string{})
	}
	return s.scanWebhook(s.pool.QueryRow(ctx, `
  UPDATE webhooks SET name=coalesce($2, name), url=coalesce($3, url), events=coalesce($4, events),
    enabled=coalesce($5, enabled), repository_ids=coalesce($6, repository_ids), formats=coalesce($7, formats),
    secret=coalesce($8, secret), headers=coalesce($9, headers),
    target_version=CASE WHEN $3 IS NOT NULL AND $3 <> url THEN target_version + 1 ELSE target_version END,
    updated_at=NOW()
  WHERE id=$1 RETURNING `+webhookColumns, id, patch.Name, patch.URL, patch.Events, patch.Enabled,
		patch.RepositoryIDs, patch.Formats, secret, headers))
}

func (s *Store) ListWebhooks(ctx context.Context) ([]domain.Webhook, error) {
	return s.listWebhooks(ctx, false)
}

func (s *Store) ListEnabledWebhooks(ctx context.Context) ([]domain.Webhook, error) {
	return s.listWebhooks(ctx, true)
}

func (s *Store) listWebhooks(ctx context.Context, enabledOnly bool) ([]domain.Webhook, error) {
	query := "SELECT " + webhookColumns + " FROM webhooks"
	if enabledOnly {
		query += " WHERE enabled"
	}
	rows, err := s.pool.Query(ctx, query+" ORDER BY name")
	if err != nil {
		return nil, domain.Internal("list webhooks", err)
	}
	defer rows.Close()
	var items []domain.Webhook
	for rows.Next() {
		wh, err := s.scanWebhook(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, wh)
	}
	if err := rows.Err(); err != nil {
		return nil, domain.Internal("iterate webhooks", err)
	}
	return items, nil
}

func (s *Store) scanWebhook(row pgx.Row) (domain.Webhook, error) {
	var wh domain.Webhook
	var headers string
	err := row.Scan(&wh.ID, &wh.Name, &wh.URL, &wh.Secret, &wh.Events, &wh.Enabled,
		&wh.RepositoryIDs, &wh.Formats, &headers, &wh.TargetVersion, &wh.CreatedAt, &wh.UpdatedAt)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return domain.Webhook{}, domain.NotFound("webhook not found")
	case isUniqueViolation(err):
		return domain.Webhook{}, domain.Conflict("webhook with this name already exists")
	case err != nil:
		return domain.Webhook{}, domain.Internal("read webhook", err)
	}
	if err := s.reveal(webhookSecret, wh.ID.String(), &wh.Secret); err != nil {
		return domain.Webhook{}, err
	}
	if err := s.reveal(webhookHeaders, wh.ID.String(), &headers); err != nil {
		return domain.Webhook{}, err
	}
	if headers != "" {
		if err := json.Unmarshal([]byte(headers), &wh.Headers); err != nil {
			return domain.Webhook{}, domain.Internal("decode webhook headers", err)
		}
	}
	return wh, nil
}

func (s *Store) sealWebhookHeaders(id domain.WebhookID, headers map[string]string) (string, error) {
	if len(headers) == 0 {
		return "", nil
	}
	raw, err := json.Marshal(headers)
	if err != nil {
		return "", domain.Internal("encode webhook headers", err)
	}
	return s.seal(webhookHeaders, id.String(), string(raw)), nil
}
