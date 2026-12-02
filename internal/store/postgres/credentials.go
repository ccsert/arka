package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"strings"
)

// Binding ciphertext to its row and column prevents copying a valid secret into
// a different configuration. Name-keyed upserts retain the existing row's ID.
type protectedColumn struct {
	table, column, identity string
	json                    bool
}

var (
	repositoryConfig  = protectedColumn{"repositories", "upstream_config", "id", true}
	poolConfig        = protectedColumn{"storage_pools", "config", "id", true}
	ldapPassword      = protectedColumn{"ldap_providers", "bind_password", "name", false}
	oidcSecret        = protectedColumn{"oidc_providers", "client_secret", "name", false}
	webhookHeaders    = protectedColumn{"webhooks", "headers", "id", false}
	webhookSecret     = protectedColumn{"webhooks", "secret", "id", false}
	signingPrivate    = protectedColumn{"signing_keys", "private_key_pem", "id", false}
	migrationUsername = protectedColumn{"migration_sources", "username", "id", false}
	migrationPassword = protectedColumn{"migration_sources", "password", "id", false}
	migrationToken    = protectedColumn{"migration_sources", "bearer_token", "id", false}
	migrationConfig   = protectedColumn{"migration_sources", "config", "id", true}
)

func (c protectedColumn) scope(id string) string { return c.table + "." + c.column + "/" + id }
func (s *Store) seal(c protectedColumn, id, val string) string {
	if val == "" || c.json && val == "{}" {
		return val
	}
	sealed := s.keys.Seal(c.scope(id), val)
	if !c.json {
		return sealed
	}
	b, _ := json.Marshal(sealed)
	return string(b)
}
func (s *Store) open(c protectedColumn, id, input string) (string, string, error) {
	if c.json {
		if !strings.HasPrefix(strings.TrimSpace(input), "\"") {
			return input, "", nil
		}
		var envelope string
		if json.Unmarshal([]byte(input), &envelope) != nil {
			return "", "", errors.New("invalid protected JSON configuration")
		}
		if !strings.HasPrefix(envelope, "enc:") {
			return input, "", nil
		}
		input = envelope
	}
	return s.keys.Open(c.scope(id), input)
}
func (s *Store) reveal(c protectedColumn, id string, val *string) error {
	plain, _, err := s.open(c, id, *val)
	*val = plain
	return err
}
func (s *Store) revealJSON(c protectedColumn, id string, raw []byte) (json.RawMessage, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	v, _, err := s.open(c, id, string(raw))
	if err != nil {
		return nil, err
	}
	return json.RawMessage(v), nil
}

// ReencryptCredentials verifies every protected value and reseals old keys. First
// deploy both readable keys to every replica, then switch writers and run this.
func (s *Store) ReencryptCredentials(ctx context.Context) error {
	return s.upgradeCredentials(ctx, true)
}
func (s *Store) upgradeCredentials(ctx context.Context, rotate bool) error {
	for _, c := range []protectedColumn{repositoryConfig, poolConfig, ldapPassword, oidcSecret, webhookSecret, webhookHeaders, signingPrivate, migrationUsername, migrationPassword, migrationToken, migrationConfig} {
		if err := s.upgradeColumn(ctx, c, rotate); err != nil {
			return fmt.Errorf("upgrade %s.%s: %w", c.table, c.column, err)
		}
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var value string
		err := tx.QueryRow(ctx, "SELECT value_json::text FROM system_settings WHERE key=$1 FOR UPDATE", proxyKey).Scan(&value)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		plain, kid, err := s.open(systemProxyColumn, proxyKey, value)
		if err != nil {
			return err
		}
		if kid == s.keys.ActiveID() || kid != "" && !rotate {
			return nil
		}
		_, err = tx.Exec(ctx, "UPDATE system_settings SET value_json=$2 WHERE key=$1", proxyKey, s.seal(systemProxyColumn, proxyKey, plain))
		return err
	})
}
func (s *Store) upgradeColumn(ctx context.Context, c protectedColumn, rotate bool) error {
	var after *uuid.UUID
	for {
		count := 0
		err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			// Identifiers come exclusively from the fixed catalog above.
			query := fmt.Sprintf("SELECT id,%s::text AS identity,%s::text AS value FROM %s WHERE %s IS NOT NULL AND ($1::uuid IS NULL OR id>$1) ORDER BY id LIMIT 128 FOR UPDATE", c.identity, c.column, c.table, c.column)
			rows, err := tx.Query(ctx, query, after)
			if err != nil {
				return err
			}
			type row struct {
				ID              uuid.UUID
				Identity, Value string
			}
			chunk, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
			if err != nil {
				return err
			}
			for _, r := range chunk {
				after = &r.ID
				count++
				plain, kid, err := s.open(c, r.Identity, r.Value)
				if err != nil {
					return err
				}
				if plain == "" || c.json && plain == "{}" || kid == s.keys.ActiveID() || kid != "" && !rotate {
					continue
				}
				sql := fmt.Sprintf("UPDATE %s SET %s=$2 WHERE id=$1", c.table, c.column)
				if _, err = tx.Exec(ctx, sql, r.ID, s.seal(c, r.Identity, plain)); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil || count < 128 {
			return err
		}
	}
}
