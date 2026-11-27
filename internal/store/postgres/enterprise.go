package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/jackc/pgx/v5"
)

var _ spi.EnterpriseStore = (*Store)(nil)

// ---------------------------------------------------------------------------
// WebhookStore
// ---------------------------------------------------------------------------

func (s *Store) CreateWebhook(ctx context.Context, wh domain.Webhook) (domain.Webhook, error) {
	if wh.ID.IsZero() {
		wh.ID = domain.NewWebhookID()
	}
	if wh.Events == nil {
		wh.Events = []string{}
	}
	var out domain.Webhook
	err := s.pool.QueryRow(ctx, `
		INSERT INTO webhooks (id, name, url, secret, events, enabled)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id, name, url, secret, events, enabled, created_at, updated_at
	`, wh.ID, wh.Name, wh.URL, s.seal(webhookSecret, wh.ID.String(), wh.Secret), wh.Events, wh.Enabled).Scan(
		&out.ID, &out.Name, &out.URL, &out.Secret, &out.Events, &out.Enabled, &out.CreatedAt, &out.UpdatedAt,
	)
	if isUniqueViolation(err) {
		return domain.Webhook{}, domain.Conflict("webhook with this name already exists")
	}
	if err != nil {
		return domain.Webhook{}, domain.Internal("create webhook", err)
	}
	if err := s.reveal(webhookSecret, out.ID.String(), &out.Secret); err != nil {
		return domain.Webhook{}, err
	}
	if out.Events == nil {
		out.Events = []string{}
	}
	return out, nil
}

func (s *Store) GetWebhook(ctx context.Context, id domain.WebhookID) (domain.Webhook, error) {
	var out domain.Webhook
	err := s.pool.QueryRow(ctx, `
		SELECT id, name, url, secret, events, enabled, created_at, updated_at
		FROM webhooks WHERE id = $1
	`, id).Scan(
		&out.ID, &out.Name, &out.URL, &out.Secret, &out.Events, &out.Enabled, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Webhook{}, domain.NotFound("webhook not found")
	}
	if err != nil {
		return domain.Webhook{}, domain.Internal("get webhook", err)
	}
	if err := s.reveal(webhookSecret, out.ID.String(), &out.Secret); err != nil {
		return domain.Webhook{}, err
	}
	if out.Events == nil {
		out.Events = []string{}
	}
	return out, nil
}

func (s *Store) ListWebhooks(ctx context.Context) ([]domain.Webhook, error) {
	return s.listWebhooks(ctx, false)
}
func (s *Store) ListEnabledWebhooks(ctx context.Context) ([]domain.Webhook, error) {
	return s.listWebhooks(ctx, true)
}
func (s *Store) listWebhooks(ctx context.Context, enabledOnly bool) ([]domain.Webhook, error) {
	query := "SELECT id,name,url,secret,events,enabled,created_at,updated_at FROM webhooks"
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
		var w domain.Webhook
		if err := rows.Scan(&w.ID, &w.Name, &w.URL, &w.Secret, &w.Events, &w.Enabled, &w.CreatedAt, &w.UpdatedAt); err != nil {
			return nil, domain.Internal("scan webhook", err)
		}
		if err := s.reveal(webhookSecret, w.ID.String(), &w.Secret); err != nil {
			return nil, err
		}
		if w.Events == nil {
			w.Events = []string{}
		}
		items = append(items, w)
	}
	if err := rows.Err(); err != nil {
		return nil, domain.Internal("iterate webhooks", err)
	}
	return items, nil
}

func (s *Store) DeleteWebhook(ctx context.Context, id domain.WebhookID) error {
	tag, err := s.pool.Exec(ctx, "DELETE FROM webhooks WHERE id = $1", id)
	if err != nil {
		return domain.Internal("delete webhook", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.NotFound("webhook not found")
	}
	return nil
}

func (s *Store) InsertWebhookDelivery(ctx context.Context, d domain.WebhookDelivery) error {
	if d.ID.IsZero() {
		d.ID = domain.NewWebhookDeliveryID()
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO webhook_deliveries (id, webhook_id, event_action, payload, status_code, success, error_message, duration_ms, created_at)
		VALUES ($1, $2, $3, $4::jsonb, $5, $6, $7, $8, COALESCE(NULLIF($9::timestamptz, '0001-01-01 00:00:00+00'::timestamptz), NOW()))
	`, d.ID, d.WebhookID, d.EventAction, ensureJSON(d.Payload), d.StatusCode, d.Success, d.ErrorMessage, d.DurationMs, d.CreatedAt)
	if isForeignKeyViolation(err) {
		return domain.NotFound("webhook not found")
	}
	if err != nil {
		return domain.Internal("insert webhook delivery", err)
	}
	return nil
}

func (s *Store) GetWebhookDelivery(ctx context.Context, id domain.WebhookDeliveryID) (domain.WebhookDelivery, error) {
	var out domain.WebhookDelivery
	err := s.pool.QueryRow(ctx, `
		SELECT id, webhook_id, event_action, payload, status_code, success, error_message, duration_ms, created_at
		FROM webhook_deliveries WHERE id = $1
	`, id).Scan(
		&out.ID, &out.WebhookID, &out.EventAction, &out.Payload, &out.StatusCode, &out.Success, &out.ErrorMessage, &out.DurationMs, &out.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.WebhookDelivery{}, domain.NotFound("webhook delivery not found")
	}
	if err != nil {
		return domain.WebhookDelivery{}, domain.Internal("get webhook delivery", err)
	}
	return out, nil
}

func (s *Store) ListWebhookDeliveries(ctx context.Context, webhookID domain.WebhookID, limit int) ([]domain.WebhookDelivery, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, webhook_id, event_action, payload, status_code, success, error_message, duration_ms, created_at
		FROM webhook_deliveries
		WHERE webhook_id = $1
		ORDER BY created_at DESC
		LIMIT $2
	`, webhookID, limit)
	if err != nil {
		return nil, domain.Internal("list webhook deliveries", err)
	}
	defer rows.Close()

	var items []domain.WebhookDelivery
	for rows.Next() {
		var d domain.WebhookDelivery
		if err := rows.Scan(&d.ID, &d.WebhookID, &d.EventAction, &d.Payload, &d.StatusCode, &d.Success, &d.ErrorMessage, &d.DurationMs, &d.CreatedAt); err != nil {
			return nil, domain.Internal("scan webhook delivery", err)
		}
		items = append(items, d)
	}
	if err := rows.Err(); err != nil {
		return nil, domain.Internal("iterate webhook deliveries", err)
	}
	return items, nil
}

// ---------------------------------------------------------------------------
// RetentionStore
// ---------------------------------------------------------------------------

func (s *Store) UpsertRetentionPolicy(ctx context.Context, pol domain.RetentionPolicy) (domain.RetentionPolicy, error) {
	if pol.ID.IsZero() {
		pol.ID = domain.NewRetentionPolicyID()
	}
	var out domain.RetentionPolicy
	err := s.pool.QueryRow(ctx, `
		INSERT INTO retention_policies (id, repo_id, enabled, max_age_days, keep_last_versions, path_prefix, include_regex, exclude_regex, min_size_bytes)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (repo_id) DO UPDATE SET
			enabled = EXCLUDED.enabled,
			max_age_days = EXCLUDED.max_age_days,
			keep_last_versions = EXCLUDED.keep_last_versions,
			path_prefix = EXCLUDED.path_prefix,
 include_regex = EXCLUDED.include_regex,
 exclude_regex = EXCLUDED.exclude_regex,
 min_size_bytes = EXCLUDED.min_size_bytes,
			updated_at = NOW()
		RETURNING id, repo_id, enabled, max_age_days, keep_last_versions, path_prefix, include_regex, exclude_regex, min_size_bytes, last_run_at, created_at, updated_at
	`, pol.ID, pol.RepoID, pol.Enabled, pol.MaxAgeDays, pol.KeepLastVersions, pol.PathPrefix, pol.IncludeRegex, pol.ExcludeRegex, pol.MinSizeBytes).Scan(
		&out.ID, &out.RepoID, &out.Enabled, &out.MaxAgeDays, &out.KeepLastVersions, &out.PathPrefix, &out.IncludeRegex, &out.ExcludeRegex, &out.MinSizeBytes, &out.LastRunAt, &out.CreatedAt, &out.UpdatedAt,
	)
	if isForeignKeyViolation(err) {
		return domain.RetentionPolicy{}, domain.NotFound("repository not found")
	}
	if err != nil {
		return domain.RetentionPolicy{}, domain.Internal("upsert retention policy", err)
	}
	return out, nil
}

func (s *Store) GetRetentionPolicyByRepo(ctx context.Context, repoID domain.RepoID) (domain.RetentionPolicy, error) {
	var out domain.RetentionPolicy
	err := s.pool.QueryRow(ctx, `
		SELECT id, repo_id, enabled, max_age_days, keep_last_versions, path_prefix, include_regex, exclude_regex, min_size_bytes, last_run_at, created_at, updated_at
		FROM retention_policies WHERE repo_id = $1
	`, repoID).Scan(
		&out.ID, &out.RepoID, &out.Enabled, &out.MaxAgeDays, &out.KeepLastVersions, &out.PathPrefix, &out.IncludeRegex, &out.ExcludeRegex, &out.MinSizeBytes, &out.LastRunAt, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.RetentionPolicy{}, domain.NotFound("retention policy not found")
	}
	if err != nil {
		return domain.RetentionPolicy{}, domain.Internal("get retention policy", err)
	}
	return out, nil
}

func (s *Store) ListRetentionPolicies(ctx context.Context) ([]domain.RetentionPolicy, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, repo_id, enabled, max_age_days, keep_last_versions, path_prefix, include_regex, exclude_regex, min_size_bytes, last_run_at, created_at, updated_at
		FROM retention_policies ORDER BY created_at ASC
	`)
	if err != nil {
		return nil, domain.Internal("list retention policies", err)
	}
	defer rows.Close()

	var items []domain.RetentionPolicy
	for rows.Next() {
		var p domain.RetentionPolicy
		if err := rows.Scan(&p.ID, &p.RepoID, &p.Enabled, &p.MaxAgeDays, &p.KeepLastVersions, &p.PathPrefix, &p.IncludeRegex, &p.ExcludeRegex, &p.MinSizeBytes, &p.LastRunAt, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, domain.Internal("scan retention policy", err)
		}
		items = append(items, p)
	}
	if err := rows.Err(); err != nil {
		return nil, domain.Internal("iterate retention policies", err)
	}
	return items, nil
}

func (s *Store) TouchRetentionPolicyRun(ctx context.Context, repoID domain.RepoID, at time.Time) error {
	if at.IsZero() {
		at = time.Now().UTC()
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE retention_policies
		SET last_run_at = $2,
		    updated_at = NOW()
		WHERE repo_id = $1
	`, repoID, at)
	if err != nil {
		return domain.Internal("touch retention policy run", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.NotFound("retention policy not found")
	}
	return nil
}

func (s *Store) DeleteRetentionPolicy(ctx context.Context, repoID domain.RepoID) error {
	tag, err := s.pool.Exec(ctx, "DELETE FROM retention_policies WHERE repo_id = $1", repoID)
	if err != nil {
		return domain.Internal("delete retention policy", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.NotFound("retention policy not found")
	}
	return nil
}

func (s *Store) ListUnreferencedBlobs(ctx context.Context, limit int) ([]domain.Blob, error) {
	if limit <= 0 {
		limit = 200
	} else if limit > 2000 {
		limit = 2000
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, pool_id, sha256, sha1, md5, size_bytes, created_at
		FROM blobs
		WHERE NOT EXISTS (SELECT 1 FROM assets a WHERE a.blob_id = blobs.id)
		ORDER BY created_at ASC
		LIMIT $1
	`, limit)
	if err != nil {
		return nil, domain.Internal("list unreferenced blobs", err)
	}
	defer rows.Close()

	var items []domain.Blob
	for rows.Next() {
		var b domain.Blob
		if err := rows.Scan(&b.ID, &b.PoolID, &b.SHA256, &b.SHA1, &b.MD5, &b.SizeBytes, &b.CreatedAt); err != nil {
			return nil, domain.Internal("scan unreferenced blob", err)
		}
		items = append(items, b)
	}
	if err := rows.Err(); err != nil {
		return nil, domain.Internal("iterate unreferenced blobs", err)
	}
	return items, nil
}

func (s *Store) DeleteBlobIfUnreferenced(ctx context.Context, blobID domain.BlobID) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM blobs
		WHERE id = $1
		  AND NOT EXISTS (SELECT 1 FROM assets a WHERE a.blob_id = blobs.id)
	`, blobID)
	if err != nil {
		return false, domain.Internal("delete unreferenced blob", err)
	}
	return tag.RowsAffected() > 0, nil
}

// ---------------------------------------------------------------------------
// OIDCStore
// ---------------------------------------------------------------------------

func (s *Store) UpsertOIDCProvider(ctx context.Context, p domain.OIDCProvider) (domain.OIDCProvider, error) {
	if p.ID.IsZero() {
		p.ID = domain.NewOIDCProviderID()
	}
	if len(p.Scopes) == 0 {
		p.Scopes = []string{"openid", "profile", "email"}
	}
	if p.AdminGroups == nil {
		p.AdminGroups = []string{}
	}
	if p.DefaultRole == "" {
		p.DefaultRole = domain.RoleMember
	}

	var out domain.OIDCProvider
	var role string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO oidc_providers (id, name, issuer_url, client_id, client_secret, redirect_url, scopes, default_role, admin_groups, enabled)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (name) DO UPDATE SET
			issuer_url = EXCLUDED.issuer_url,
			client_id = EXCLUDED.client_id,
			client_secret = EXCLUDED.client_secret,
			redirect_url = EXCLUDED.redirect_url,
			scopes = EXCLUDED.scopes,
			default_role = EXCLUDED.default_role,
			admin_groups = EXCLUDED.admin_groups,
			enabled = EXCLUDED.enabled,
			updated_at = NOW()
		RETURNING id, name, issuer_url, client_id, client_secret, redirect_url, scopes, default_role, admin_groups, enabled, created_at, updated_at
	`, p.ID, p.Name, p.IssuerURL, p.ClientID, s.seal(oidcSecret, p.Name, p.ClientSecret), p.RedirectURL, p.Scopes, string(p.DefaultRole), p.AdminGroups, p.Enabled).Scan(
		&out.ID, &out.Name, &out.IssuerURL, &out.ClientID, &out.ClientSecret, &out.RedirectURL,
		&out.Scopes, &role, &out.AdminGroups, &out.Enabled, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		return domain.OIDCProvider{}, domain.Internal("upsert oidc provider", err)
	}
	if err := s.reveal(oidcSecret, out.Name, &out.ClientSecret); err != nil {
		return domain.OIDCProvider{}, err
	}
	out.DefaultRole = domain.Role(role)
	if out.Scopes == nil {
		out.Scopes = []string{}
	}
	if out.AdminGroups == nil {
		out.AdminGroups = []string{}
	}
	return out, nil
}

func (s *Store) scanOIDCProvider(row pgx.Row) (domain.OIDCProvider, error) {
	var out domain.OIDCProvider
	var role string
	err := row.Scan(
		&out.ID, &out.Name, &out.IssuerURL, &out.ClientID, &out.ClientSecret, &out.RedirectURL,
		&out.Scopes, &role, &out.AdminGroups, &out.Enabled, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.OIDCProvider{}, domain.NotFound("oidc provider not found")
	}
	if err != nil {
		return domain.OIDCProvider{}, domain.Internal("query oidc provider", err)
	}
	if err := s.reveal(oidcSecret, out.Name, &out.ClientSecret); err != nil {
		return domain.OIDCProvider{}, err
	}
	out.DefaultRole = domain.Role(role)
	if out.Scopes == nil {
		out.Scopes = []string{}
	}
	if out.AdminGroups == nil {
		out.AdminGroups = []string{}
	}
	return out, nil
}

func (s *Store) GetOIDCProvider(ctx context.Context, id domain.OIDCProviderID) (domain.OIDCProvider, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT id, name, issuer_url, client_id, client_secret, redirect_url, scopes, default_role, admin_groups, enabled, created_at, updated_at
		FROM oidc_providers WHERE id = $1
	`, id)
	return s.scanOIDCProvider(row)
}

func (s *Store) GetOIDCProviderByName(ctx context.Context, name string) (domain.OIDCProvider, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT id, name, issuer_url, client_id, client_secret, redirect_url, scopes, default_role, admin_groups, enabled, created_at, updated_at
		FROM oidc_providers WHERE name = $1
	`, name)
	return s.scanOIDCProvider(row)
}

func (s *Store) ListOIDCProviders(ctx context.Context) ([]domain.OIDCProvider, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, name, issuer_url, client_id, client_secret, redirect_url, scopes, default_role, admin_groups, enabled, created_at, updated_at
		FROM oidc_providers ORDER BY name ASC
	`)
	if err != nil {
		return nil, domain.Internal("list oidc providers", err)
	}
	defer rows.Close()

	var items []domain.OIDCProvider
	for rows.Next() {
		var p domain.OIDCProvider
		var role string
		if err := rows.Scan(
			&p.ID, &p.Name, &p.IssuerURL, &p.ClientID, &p.ClientSecret, &p.RedirectURL,
			&p.Scopes, &role, &p.AdminGroups, &p.Enabled, &p.CreatedAt, &p.UpdatedAt,
		); err != nil {
			return nil, domain.Internal("scan oidc provider", err)
		}
		if err := s.reveal(oidcSecret, p.Name, &p.ClientSecret); err != nil {
			return nil, err
		}
		p.DefaultRole = domain.Role(role)
		if p.Scopes == nil {
			p.Scopes = []string{}
		}
		if p.AdminGroups == nil {
			p.AdminGroups = []string{}
		}
		items = append(items, p)
	}
	if err := rows.Err(); err != nil {
		return nil, domain.Internal("iterate oidc providers", err)
	}
	return items, nil
}

func (s *Store) DeleteOIDCProvider(ctx context.Context, id domain.OIDCProviderID) error {
	tag, err := s.pool.Exec(ctx, "DELETE FROM oidc_providers WHERE id = $1", id)
	if err != nil {
		return domain.Internal("delete oidc provider", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.NotFound("oidc provider not found")
	}
	return nil
}
