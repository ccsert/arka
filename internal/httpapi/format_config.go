package httpapi

import (
	"context"
	"encoding/json"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/pkg/api"
)

func repositoryFormatConfig(ctx context.Context, cfg *api.RepositoryFormatConfig) (json.RawMessage, error) {
	if cfg == nil {
		return nil, nil
	}
	if cfg.OHPMPublishKeys != nil {
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, err
		}
	}
	return json.Marshal(cfg)
}

func repositoryFormatConfigView(raw json.RawMessage) *api.RepositoryFormatConfig {
	var cfg api.RepositoryFormatConfig
	if len(raw) == 0 || json.Unmarshal(raw, &cfg) != nil || cfg == (api.RepositoryFormatConfig{}) {
		return nil
	}
	return &cfg
}
