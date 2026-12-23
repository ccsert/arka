package retention

import (
	"context"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (s *Service) holdStore(ctx context.Context, actor domain.Principal, repo domain.RepoID) (spi.RetentionHoldStore, error) {
	if err := s.protectionAccess(ctx, actor, repo); err != nil {
		return nil, err
	}
	store, ok := s.retention.(spi.RetentionHoldStore)
	if !ok {
		return nil, domain.InvalidState("retention holds unavailable")
	}
	return store, nil
}

func (s *Service) ListHolds(ctx context.Context, actor domain.Principal, id domain.RepoID, path string, limit, offset int) (domain.RetentionHoldPage, error) {
	store, err := s.holdStore(ctx, actor, id)
	if err != nil {
		return domain.RetentionHoldPage{}, err
	}
	return store.ListRetentionHolds(ctx, id, path, limit, offset)
}

func (s *Service) ChangeHolds(ctx context.Context, actor domain.Principal, c domain.RetentionHoldChange) error {
	store, err := s.holdStore(ctx, actor, c.RepoID)
	if err != nil {
		return err
	}
	if d := c.Duplicates; d != nil {
		if !c.ExtendOnly || c.Release || len(c.Targets) > 0 || d.RepoID == nil || *d.RepoID != c.RepoID || d.Total < 1 || d.Revision == "" || c.Days < 0 || c.Days > 3650 {
			return domain.InvalidInput("duplicate holds require one reviewed repository and extend-only protection")
		}
		return store.ChangeRetentionHolds(ctx, c)
	}
	if c.Days < 0 || c.Days > 3650 || c.Release && (c.Days != 0 || c.ExtendOnly) || len(c.Targets) == 0 || len(c.Targets) > 100 {
		return domain.InvalidInput("invalid retention hold duration or batch size")
	}
	seen := make(map[string]bool)
	for _, t := range c.Targets {
		if t.Path == "" || !auth.ValidResourcePath(t.Path) || strings.HasPrefix(t.Path, "/") || strings.HasSuffix(t.Path, "/") || strings.Contains(t.Path, "//") || seen[t.Path] || t.Revision < 0 || c.Release && t.Revision == 0 || len(t.SHA256) != 64 {
			return domain.InvalidInput("provide distinct file paths, digests and hold revisions")
		}
		seen[t.Path] = true
	}
	return store.ChangeRetentionHolds(ctx, c)
}
