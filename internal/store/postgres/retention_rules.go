package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/jackc/pgx/v5"
)

type retentionRuleConfig struct {
	Enabled bool                   `json:"enabled"`
	Rules   []domain.RetentionRule `json:"rules"`
}

func encodeRetentionRules(p domain.RetentionPolicy) ([]byte, error) {
	raw, err := json.Marshal(retentionRuleConfig{Enabled: p.Enabled && !p.ManualOnly, Rules: p.Rules})
	if err != nil {
		return nil, domain.Internal("encode retention rules", err)
	}
	return raw, nil
}

func decodeRetentionRules(p *domain.RetentionPolicy, raw []byte) error {
	if raw == nil {
		p.Enabled = p.Enabled || p.ManualOnly
		return nil
	}
	var config retentionRuleConfig
	if err := json.Unmarshal(raw, &config); err != nil {
		return domain.Internal("decode retention rules", err)
	}
	if len(config.Rules) == 0 {
		return domain.InvalidState("combined retention rules are missing")
	}
	p.Rules, p.Enabled = config.Rules, config.Enabled || p.ManualOnly
	return nil
}

// LockRetentionPolicyRevision prevents a run from committing against a policy
// changed after planning. The lock lives inside the publication transaction.
func (s *Store) LockRetentionPolicyRevision(ctx context.Context, repo domain.RepoID, expected time.Time) error {
	p, ok := ctx.Value(publicationKey{}).(publication)
	if !ok || p.repo != repo || p.store != s {
		return domain.InvalidState("retention policy revision requires a publication transaction")
	}
	var current time.Time
	err := p.tx.QueryRow(ctx, "SELECT updated_at FROM retention_policies WHERE repo_id=$1 FOR SHARE", repo).Scan(&current)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !current.Equal(expected)) {
		return domain.Conflict("retention policy changed during planning")
	}
	if err != nil {
		return domain.Internal("check retention policy revision", err)
	}
	return nil
}
