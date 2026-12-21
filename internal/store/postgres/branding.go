package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/jackc/pgx/v5"
)

const brandingSettingKey = "branding"

type brandingRecord struct {
	SiteName         string `json:"siteName,omitempty"`
	Subtitle         string `json:"subtitle,omitempty"`
	LightLogoDataURL string `json:"lightLogoDataUrl,omitempty"`
	DarkLogoDataURL  string `json:"darkLogoDataUrl,omitempty"`
}

func (s *Store) GetSystemBranding(ctx context.Context) (domain.SystemBranding, error) {
	var raw []byte
	var updatedAt time.Time
	err := s.readQueries(ctx).QueryRow(
		ctx,
		"SELECT value_json, updated_at FROM system_settings WHERE key=$1",
		brandingSettingKey,
	).Scan(&raw, &updatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.SystemBranding{}, nil
	}
	if err != nil {
		return domain.SystemBranding{}, domain.Internal("load system branding", err)
	}
	var rec brandingRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return domain.SystemBranding{}, domain.Internal("decode system branding", err)
	}
	return domain.SystemBranding{
		SiteName:         rec.SiteName,
		Subtitle:         rec.Subtitle,
		LightLogoDataURL: rec.LightLogoDataURL,
		DarkLogoDataURL:  rec.DarkLogoDataURL,
		UpdatedAt:        updatedAt.UTC(),
	}, nil
}

func (s *Store) PutSystemBranding(ctx context.Context, b domain.SystemBranding) (domain.SystemBranding, error) {
	rec := brandingRecord{
		SiteName:         b.SiteName,
		Subtitle:         b.Subtitle,
		LightLogoDataURL: b.LightLogoDataURL,
		DarkLogoDataURL:  b.DarkLogoDataURL,
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return domain.SystemBranding{}, domain.Internal("encode system branding", err)
	}
	var updatedAt time.Time
	err = s.pool.QueryRow(
		ctx,
		`INSERT INTO system_settings(key, value_json, updated_at)
		 VALUES ($1, $2::jsonb, NOW())
		 ON CONFLICT (key) DO UPDATE
		   SET value_json = EXCLUDED.value_json, updated_at = NOW()
		 RETURNING updated_at`,
		brandingSettingKey,
		string(raw),
	).Scan(&updatedAt)
	if err != nil {
		return domain.SystemBranding{}, domain.Internal("save system branding", err)
	}
	b.UpdatedAt = updatedAt.UTC()
	return b, nil
}

func (s *Store) DeleteSystemBranding(ctx context.Context) error {
	if _, err := s.pool.Exec(ctx, "DELETE FROM system_settings WHERE key=$1", brandingSettingKey); err != nil {
		return domain.Internal("reset system branding", err)
	}
	return nil
}
