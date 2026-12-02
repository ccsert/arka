package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/ccsert/arka/internal/config"
	"github.com/ccsert/arka/internal/domain"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"net/url"
	"os"
	"strings"
	"testing"
)

func TestCredentialKeyRequired(t *testing.T) {
	t.Setenv("ARKA_ENV", "production")
	t.Setenv("ARKA_CREDENTIAL_KEY", "")
	if _, err := config.CredentialKeys(); err == nil {
		t.Fatal("expected missing key to block production startup")
	}
}
func TestLiveCredentialUpgradeAndRotation(t *testing.T) {
	dsn := os.Getenv("ARKA_TEST_USAGE_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	root, err := pgx.Connect(ctx, dsn)
	must(err)
	defer root.Close(context.Background())
	schema := "cred_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	_, err = root.Exec(ctx, "CREATE SCHEMA "+schema)
	must(err)
	defer func() { _, err := root.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); must(err) }()
	u, err := url.Parse(dsn)
	must(err)
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	oldKey, newKey := strings.Repeat("ba", 32), strings.Repeat("cd", 32)
	t.Setenv("ARKA_CREDENTIAL_KEY", oldKey)
	t.Setenv("ARKA_CREDENTIAL_KEY_ID", "old")
	t.Setenv("ARKA_CREDENTIAL_PREVIOUS_KEYS", "")
	t.Setenv("ARKA_CREDENTIAL_REENCRYPT", "false")
	s, err := Open(ctx, u.String())
	must(err)
	defer s.Close()
	must(s.Migrate(ctx))
	const secret = "test-sensitive-marker"
	pc := json.RawMessage(`{"secretKey":"test-sensitive-marker"}`)
	up := domain.UpstreamConfig{URL: "https://example.invalid", Password: secret, BearerToken: secret, ProxyPassword: secret}
	pool, err := s.CreatePool(ctx, domain.StoragePool{Name: "pool", Driver: "s3", Config: pc})
	must(err)
	repo, err := s.CreateRepository(ctx, domain.Repository{Name: "proxy", Format: "raw", Type: domain.RepoTypeProxy, PoolID: pool.ID, Upstream: &up})
	must(err)
	ldap, err := s.UpsertLDAPProvider(ctx, domain.LDAPProvider{Name: "ldap", DefaultRole: domain.RoleMember, BindPassword: secret})
	must(err)
	oidc, err := s.UpsertOIDCProvider(ctx, domain.OIDCProvider{Name: "oidc", ClientSecret: secret})
	must(err)
	hook, err := s.CreateWebhook(ctx, domain.Webhook{Name: "hook", Secret: secret, Headers: map[string]string{"Authorization": secret}})
	must(err)
	src, err := s.CreateMigrationSource(ctx, domain.MigrationSource{Name: "from", Driver: "nexus3", Username: secret, Password: secret, BearerToken: secret, Config: pc})
	must(err)
	key, err := s.CreateSigningKey(ctx, domain.SigningKey{ID: domain.NewSigningKeyID(), RepoID: &repo.ID, Name: "sign", Algorithm: "rsa-2048", PrivateKeyPEM: secret, Enabled: true})
	must(err)
	if repo.Upstream.Password != secret || ldap.BindPassword != secret || oidc.ClientSecret != secret || hook.Secret != secret || hook.Headers["Authorization"] != secret || src.Password != secret || key.PrivateKeyPEM != secret {
		t.Fatal("write read-back lost a credential")
	}
	fields := []struct {
		col    protectedColumn
		id     string
		legacy string
	}{
		{poolConfig, pool.ID.String(), string(pc)}, {repositoryConfig, repo.ID.String(), `{"url":"https://example.invalid","password":"test-sensitive-marker","bearerToken":"test-sensitive-marker","proxyPassword":"test-sensitive-marker"}`},
		{ldapPassword, ldap.ID.String(), secret}, {oidcSecret, oidc.ID.String(), secret}, {webhookSecret, hook.ID.String(), secret},
		{webhookHeaders, hook.ID.String(), `{"Authorization":"test-sensitive-marker"}`}, {migrationUsername, src.ID.String(), secret},
		{migrationPassword, src.ID.String(), secret}, {migrationToken, src.ID.String(), secret}, {migrationConfig, src.ID.String(), string(pc)}, {signingPrivate, key.ID.String(), secret},
	}
	check := func(id string) {
		t.Helper()
		for _, field := range fields {
			var db string
			must(s.pool.QueryRow(ctx, fmt.Sprintf("SELECT %s::text FROM %s WHERE id=$1", field.col.column, field.col.table), field.id).Scan(&db))
			if strings.Contains(db, secret) || !strings.Contains(db, "enc:v1:"+id+":") {
				t.Errorf("invalid persisted envelope in %s.%s", field.col.table, field.col.column)
			}
		}
	}
	check("old")
	for _, field := range fields {
		_, err := s.pool.Exec(ctx, fmt.Sprintf("UPDATE %s SET %s=$2 WHERE id=$1", field.col.table, field.col.column), field.id, field.legacy)
		must(err)
	}
	read := func(s *Store) {
		t.Helper()
		p, err := s.GetPool(ctx, pool.ID)
		must(err)
		if !strings.Contains(string(p.Config), secret) {
			t.Fatal("pool credential missing")
		}
		r, err := s.GetRepository(ctx, repo.ID)
		must(err)
		if r.Upstream.Password != secret || r.Upstream.BearerToken != secret || r.Upstream.ProxyPassword != secret {
			t.Fatal("upstream credentials missing")
		}
		l, err := s.GetLDAPProvider(ctx, ldap.ID)
		must(err)
		o, err := s.GetOIDCProvider(ctx, oidc.ID)
		must(err)
		h, err := s.GetWebhook(ctx, hook.ID)
		must(err)
		m, err := s.GetMigrationSource(ctx, src.ID)
		must(err)
		k, err := s.GetActiveSigningKeyForRepo(ctx, repo.ID)
		must(err)
		if l.BindPassword != secret || o.ClientSecret != secret || h.Secret != secret || h.Headers["Authorization"] != secret || m.Password != secret || m.BearerToken != secret || m.Username != secret || !strings.Contains(string(m.Config), secret) || k.PrivateKeyPEM != secret {
			t.Fatal("credential did not survive read-back")
		}
	}
	read(s)
	must(s.Migrate(ctx))
	check("old")
	t.Setenv("ARKA_CREDENTIAL_KEY", newKey)
	t.Setenv("ARKA_CREDENTIAL_KEY_ID", "next")
	t.Setenv("ARKA_CREDENTIAL_PREVIOUS_KEYS", `{"old":"`+oldKey+`"}`)
	next, err := Open(ctx, u.String())
	must(err)
	defer next.Close()
	must(next.Migrate(ctx))
	check("old")
	read(next)
	must(next.ReencryptCredentials(ctx))
	check("next")
	read(next)
	if err := s.Migrate(ctx); err == nil || strings.Contains(err.Error(), secret) {
		t.Fatal("obsolete key accepted or leaked")
	}
	t.Setenv("ARKA_CREDENTIAL_PREVIOUS_KEYS", "")
	restored, err := Open(ctx, u.String())
	must(err)
	defer restored.Close()
	must(restored.Migrate(ctx))
	read(restored)
	p, err := restored.CreatePool(ctx, domain.StoragePool{Name: "role", Driver: "s3", Config: json.RawMessage(`{"authMode":"aws_default","secretKey":""}`)})
	must(err)
	if !strings.Contains(string(p.Config), "aws_default") {
		t.Fatal("role-only pool failed round trip")
	}
}
