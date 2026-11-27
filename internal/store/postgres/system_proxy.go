package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/ccsert/arka/internal/domain"
	"github.com/jackc/pgx/v5"
)

const proxyKey = "outbound_proxy"

var systemProxyColumn = protectedColumn{"system_settings", "value_json", "key", true}

func (s *Store) readSystemProxy(ctx context.Context, q rowQuerier) (domain.SystemProxy, error) {
	var raw []byte
	var p domain.SystemProxy
	err := q.QueryRow(ctx, "SELECT value_json FROM system_settings WHERE key=$1", proxyKey).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	b, err := s.revealJSON(systemProxyColumn, proxyKey, raw)
	if err != nil {
		return p, err
	}
	err = json.Unmarshal(b, &p)
	return p, err
}
func (s *Store) GetSystemProxy(ctx context.Context) (domain.SystemProxy, error) {
	return s.readSystemProxy(ctx, s.readQueries(ctx))
}
func (s *Store) SystemProxyUsage(ctx context.Context) (int, error) {
	var n int
	err := s.readQueries(ctx).QueryRow(ctx, "SELECT count(*) FROM repositories WHERE repo_type='proxy' AND proxy_policy->>'OutboundProxyMode'='inherit'").Scan(&n)
	return n, err
}
func (s *Store) PutSystemProxy(ctx context.Context, p domain.SystemProxy, password *string, validate func(domain.SystemProxy) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('arka:system-proxy',0))"); err != nil {
			return err
		}
		old, err := s.readSystemProxy(ctx, tx)
		if err != nil {
			return err
		}
		if password == nil {
			if p.URL == old.URL && p.Username == old.Username {
				p.Password = old.Password
			}
		} else {
			p.Password = *password
		}
		if err := validate(p); err != nil {
			return err
		}
		raw, err := json.Marshal(p)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO system_settings(key,value_json) VALUES($1,$2) ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json,updated_at=now()`, proxyKey, s.seal(systemProxyColumn, proxyKey, string(raw)))
		return err
	})
}
