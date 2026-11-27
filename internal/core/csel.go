package core

import (
	"context"
	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/security/csel"
)

type SelectorStore interface {
	ListContentSelectors(context.Context) ([]domain.ContentSelector, error)
	GetContentSelector(context.Context, domain.SelectorID) (domain.ContentSelector, error)
	SaveContentSelector(context.Context, domain.ContentSelector, func(context.Context, domain.RepoID) error) (domain.ContentSelector, error)
	DeleteContentSelector(context.Context, domain.SelectorID) error
	SelectorCandidates(context.Context, domain.RepoID) ([]domain.SelectorAsset, bool, error)
}

func (k *Kernel) ContentSelectors() (SelectorStore, error) {
	s, ok := k.store.(SelectorStore)
	if !ok {
		return nil, domain.StorageError("content selector storage unavailable", nil)
	}
	return s, nil
}
func (k *Kernel) SaveContentSelector(ctx context.Context, v domain.ContentSelector) (domain.ContentSelector, error) {
	if _, err := csel.Compile(v.Expression); err != nil {
		return domain.ContentSelector{}, domain.InvalidInput(err.Error())
	}
	s, err := k.ContentSelectors()
	if err != nil {
		return domain.ContentSelector{}, err
	}
	return s.SaveContentSelector(ctx, v, func(txctx context.Context, id domain.RepoID) error {
		return k.RequireRepositoryAdmin(txctx, auth.PrincipalFrom(ctx), id)
	})
}

type SelectorPreview struct {
	Items                 []domain.SelectorAsset
	Scanned, Total        int
	TotalExact, Truncated bool
}

func (k *Kernel) PreviewSelector(ctx context.Context, p domain.Principal, id domain.RepoID, expr string) (SelectorPreview, error) {
	var out SelectorPreview
	match, err := csel.Compile(expr)
	if err != nil {
		return out, domain.InvalidInput(err.Error())
	}
	s, err := k.ContentSelectors()
	if err != nil {
		return out, err
	}
	err = k.withReadSnapshot(ctx, func(ctx context.Context) error {
		repo, err := k.store.GetRepository(ctx, id)
		if err != nil {
			return err
		}
		check, err := k.auth.RepositoryAccess(ctx, p, repo, domain.PermRead)
		if err != nil {
			return err
		}
		if !check(auth.ResourceScope{RepoDiscoveryOnly: true}) {
			return domain.Forbidden("repository read access required to preview its assets")
		}
		items, exact, err := s.SelectorCandidates(ctx, id)
		if err != nil {
			return err
		}
		out.TotalExact = exact
		for _, item := range items {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !check(k.AssetScope(repo, item.Path, nil)) {
				continue
			}
			out.Scanned++
			if match(repo.Format, item.Path) {
				out.Total++
				if len(out.Items) < 10 {
					out.Items = append(out.Items, item)
				}
			}
		}
		out.Truncated = !out.TotalExact || out.Total > len(out.Items)
		return nil
	})
	return out, err
}
