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
	targetVersion := d.TargetVersion
	if targetVersion <= 0 {
		targetVersion = 1
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO webhook_deliveries (id, webhook_id, event_action, payload, status_code, success, error_message, duration_ms, target_version, created_at)
		VALUES ($1, $2, $3, $4::jsonb, $5, $6, $7, $8, $9, COALESCE(NULLIF($10::timestamptz, '0001-01-01 00:00:00+00'::timestamptz), NOW()))
	`, d.ID, d.WebhookID, d.EventAction, ensureJSON(d.Payload), d.StatusCode, d.Success, d.SafeErrorMessage(), d.DurationMs, targetVersion, d.CreatedAt)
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
		SELECT id, webhook_id, event_action, payload, status_code, success, error_message, duration_ms, target_version, created_at
		FROM webhook_deliveries WHERE id = $1
	`, id).Scan(
		&out.ID, &out.WebhookID, &out.EventAction, &out.Payload, &out.StatusCode, &out.Success, &out.ErrorMessage, &out.DurationMs, &out.TargetVersion, &out.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.WebhookDelivery{}, domain.NotFound("webhook delivery not found")
	}
	if err != nil {
		return domain.WebhookDelivery{}, domain.Internal("get webhook delivery", err)
	}
	out.ErrorMessage = out.SafeErrorMessage()
	return out, nil
}

func (s *Store) ListWebhookDeliveries(ctx context.Context, webhookID domain.WebhookID, limit int) ([]domain.WebhookDelivery, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, webhook_id, event_action, payload, status_code, success, error_message, duration_ms, target_version, created_at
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
		if err := rows.Scan(&d.ID, &d.WebhookID, &d.EventAction, &d.Payload, &d.StatusCode, &d.Success, &d.ErrorMessage, &d.DurationMs, &d.TargetVersion, &d.CreatedAt); err != nil {
			return nil, domain.Internal("scan webhook delivery", err)
		}
		d.ErrorMessage = d.SafeErrorMessage()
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
	return s.saveRetentionPolicy(ctx, pol, false)
}

func (s *Store) CreateRetentionPolicy(ctx context.Context, pol domain.RetentionPolicy) (domain.RetentionPolicy, error) {
	return s.saveRetentionPolicy(ctx, pol, true)
}

func (s *Store) saveRetentionPolicy(ctx context.Context, pol domain.RetentionPolicy, createOnly bool) (domain.RetentionPolicy, error) {
	if pol.ID.IsZero() {
		pol.ID = domain.NewRetentionPolicyID()
	}
	var out domain.RetentionPolicy
	var config []byte
	var raw []byte
	if len(pol.Rules) > 0 {
		var err error
		config, err = encodeRetentionRules(pol)
		if err != nil {
			return out, err
		}
	}
	err := s.pool.QueryRow(ctx, `
		INSERT INTO retention_policies (id, repo_id, enabled, max_age_days, keep_last_versions, path_prefix, include_regex, exclude_regex, min_size_bytes, combined_rules, manual_only)
		SELECT $1, $2, $3, $4, $5, $6, $7, $8, $9, $11::jsonb, $14
		WHERE $13::timestamptz IS NULL OR EXISTS (SELECT 1 FROM retention_policies WHERE repo_id=$2 AND updated_at=$13)
		ON CONFLICT (repo_id) DO UPDATE SET
			enabled = EXCLUDED.enabled,
			max_age_days = EXCLUDED.max_age_days,
			keep_last_versions = EXCLUDED.keep_last_versions,
			path_prefix = EXCLUDED.path_prefix,
			include_regex = EXCLUDED.include_regex,
			exclude_regex = EXCLUDED.exclude_regex,
			min_size_bytes = EXCLUDED.min_size_bytes,
			combined_rules = EXCLUDED.combined_rules,
			manual_only = EXCLUDED.manual_only,
			updated_at = GREATEST(clock_timestamp(), retention_policies.updated_at + interval '1 microsecond')
		WHERE ($13::timestamptz IS NULL OR retention_policies.updated_at=$13)
		  AND NOT retention_policies.library_managed AND NOT $10::boolean AND (retention_policies.combined_rules IS NULL OR $12::boolean)
		  AND (NOT retention_policies.manual_only OR $13 IS NOT NULL OR $14)
		RETURNING id, repo_id, enabled, max_age_days, keep_last_versions, path_prefix, include_regex, exclude_regex, min_size_bytes, last_run_at, created_at, updated_at, combined_rules, manual_only,recovery_days,build_protection,protected_prefix
	`, pol.ID, pol.RepoID, pol.Enabled && !pol.ManualOnly && len(pol.Rules) == 0, pol.MaxAgeDays, pol.KeepLastVersions, pol.PathPrefix, pol.IncludeRegex, pol.ExcludeRegex, pol.MinSizeBytes, createOnly, config, pol.Rules != nil, pol.ExpectedUpdatedAt, pol.Enabled && pol.ManualOnly).Scan(
		&out.ID, &out.RepoID, &out.Enabled, &out.MaxAgeDays, &out.KeepLastVersions, &out.PathPrefix, &out.IncludeRegex, &out.ExcludeRegex, &out.MinSizeBytes, &out.LastRunAt, &out.CreatedAt, &out.UpdatedAt, &raw, &out.ManualOnly, &out.RecoveryDays, &out.BuildProtection, &out.ProtectedPrefix,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		if createOnly {
			return domain.RetentionPolicy{}, domain.Conflict("retention policy already exists")
		}
		if pol.ExpectedUpdatedAt != nil {
			return domain.RetentionPolicy{}, domain.Conflict("retention policy changed; reload before saving")
		}
		return domain.RetentionPolicy{}, domain.Conflict("send explicit groups and the current expectedUpdatedAt to change this retention policy")
	}
	if isForeignKeyViolation(err) {
		return domain.RetentionPolicy{}, domain.NotFound("repository not found")
	}
	if err != nil {
		return domain.RetentionPolicy{}, domain.Internal("upsert retention policy", err)
	}
	err = decodeRetentionRules(&out, raw)
	return out, err
}

func (s *Store) GetRetentionPolicyByRepo(ctx context.Context, repoID domain.RepoID) (p domain.RetentionPolicy, err error) {
	err = s.WithReadSnapshot(ctx, func(ctx context.Context) error {
		var loadErr error
		p, loadErr = s.readRetentionPolicy(ctx, repoID)
		return loadErr
	})
	return p, err
}

func (s *Store) readRetentionPolicy(ctx context.Context, repoID domain.RepoID) (domain.RetentionPolicy, error) {
	var managed bool
	var schedule []byte
	var out domain.RetentionPolicy
	var raw []byte
	err := s.readQueries(ctx).QueryRow(ctx, `
		SELECT id, repo_id, enabled, max_age_days, keep_last_versions, path_prefix, include_regex, exclude_regex, min_size_bytes, last_run_at, created_at, updated_at, combined_rules, manual_only, library_managed,recovery_days,build_protection,protected_prefix, shared_schedule, COALESCE(shared_job,'00000000-0000-0000-0000-000000000000'::uuid)
		FROM retention_policies WHERE repo_id = $1
	`, repoID).Scan(
		&out.ID, &out.RepoID, &out.Enabled, &out.MaxAgeDays, &out.KeepLastVersions, &out.PathPrefix, &out.IncludeRegex, &out.ExcludeRegex, &out.MinSizeBytes, &out.LastRunAt, &out.CreatedAt, &out.UpdatedAt, &raw, &out.ManualOnly, &managed, &out.RecoveryDays, &out.BuildProtection, &out.ProtectedPrefix, &schedule, &out.ScheduledJob,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.RetentionPolicy{}, domain.NotFound("retention policy not found")
	}
	if err != nil {
		return domain.RetentionPolicy{}, domain.Internal("get retention policy", err)
	}
	if managed {
		defs, err := s.retentionDefinitions(ctx, repoID)
		if err != nil {
			return domain.RetentionPolicy{}, err
		}
		if len(defs) == 0 {
			return domain.RetentionPolicy{}, domain.InvalidState("shared retention policy is missing")
		}
		if schedule != nil {
			if err := decodeSchedule(schedule, &out.Schedule); err != nil {
				return domain.RetentionPolicy{}, err
			}
		}
		return domain.RetentionPolicy{ID: out.ID, RepoID: repoID, Enabled: true, RetentionProtection: out.RetentionProtection, RecoveryDays: out.RecoveryDays, Schedule: out.Schedule, ScheduledJob: out.ScheduledJob, ManualOnly: out.Schedule == nil, Bindings: defs, CreatedAt: out.CreatedAt, UpdatedAt: out.UpdatedAt, LastRunAt: out.LastRunAt}, nil
	}
	err = decodeRetentionRules(&out, raw)
	return out, err
}

func (s *Store) ListRetentionPolicies(ctx context.Context) ([]domain.RetentionPolicy, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, repo_id, enabled, max_age_days, keep_last_versions, path_prefix, include_regex, exclude_regex, min_size_bytes, last_run_at, created_at, updated_at, combined_rules, manual_only,build_protection,protected_prefix
		FROM retention_policies WHERE NOT library_managed ORDER BY created_at ASC
	`)
	if err != nil {
		return nil, domain.Internal("list retention policies", err)
	}
	defer rows.Close()

	var items []domain.RetentionPolicy
	for rows.Next() {
		var p domain.RetentionPolicy
		var raw []byte
		if err := rows.Scan(&p.ID, &p.RepoID, &p.Enabled, &p.MaxAgeDays, &p.KeepLastVersions, &p.PathPrefix, &p.IncludeRegex, &p.ExcludeRegex, &p.MinSizeBytes, &p.LastRunAt, &p.CreatedAt, &p.UpdatedAt, &raw, &p.ManualOnly, &p.BuildProtection, &p.ProtectedPrefix); err != nil {
			return nil, domain.Internal("scan retention policy", err)
		}
		if err := decodeRetentionRules(&p, raw); err != nil {
			return nil, err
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
		SET last_run_at = GREATEST(last_run_at, $2)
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
	tag, err := s.pool.Exec(ctx, "DELETE FROM retention_policies WHERE repo_id = $1 AND NOT library_managed", repoID)
	if isForeignKeyViolation(err) {
		return domain.Conflict("retention policy has protected files")
	}
	if err != nil {
		return domain.Internal("delete retention policy", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.NotFound("retention policy not found")
	}
	return nil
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
