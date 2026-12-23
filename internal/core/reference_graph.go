package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

// Caller has checked platform administrator access. Inspections never query an
// upstream or count as client downloads. A held object can only resolve a
// path within this exact recovery batch, never a different batch or repository.
func (k *Kernel) inspectDependencies(ctx context.Context, repo domain.Repository, driver spi.ReferenceGraphInspector, roots []domain.Asset, preview bool, previewData []byte) (*domain.ReferenceGraph, error) {
	held := make(map[string]domain.Asset)
	if !preview {
		for _, a := range roots {
			held[a.Path] = a
		}
	}
	bs, err := k.ResolveBlobStore(ctx, repo.PoolID)
	if err != nil {
		return nil, err
	}
	store, ok := k.store.(spi.SharedReferenceStore)
	if !ok {
		return nil, domain.InvalidState("shared reference inventory unavailable")
	}
	src := spi.ReferenceSource{Preview: preview}
	src.Objects = func(paths []string) (map[string]domain.Asset, error) {
		live := make([]string, 0, len(paths))
		for _, path := range paths {
			if _, ok := held[path]; !ok {
				live = append(live, path)
			}
		}
		objects, err := store.ReferenceObjects(ctx, repo.ID, live)
		if err != nil {
			return nil, err
		}
		if !preview {
			for _, path := range paths {
				if file, ok := held[path]; ok {
					objects[path] = file
				}
				if a, ok := objects[path]; ok {
					exists, err := bs.Exists(ctx, a.ObjectKey())
					if err != nil {
						return nil, domain.StorageError("check referenced blob", err)
					}
					if !exists {
						delete(objects, path)
					}
				}
			}
		}
		return objects, nil
	}
	src.Lookup = func(path string) (domain.Asset, error) {
		if a, ok := held[path]; ok {
			return a, nil
		}
		a, err := k.HeadAsset(ctx, repo, path)
		if err != nil {
			return domain.Asset{}, err
		}
		if !preview {
			exists, err := bs.Exists(ctx, a.ObjectKey())
			if err != nil {
				return domain.Asset{}, domain.StorageError("check referenced object", err)
			}
			if !exists {
				return domain.Asset{}, domain.NotFound("referenced object unavailable")
			}
		}
		return a, nil
	}
	src.Read = func(a domain.Asset) ([]byte, error) {
		if len(previewData) > 0 && a.Path == roots[0].Path {
			return previewData, nil
		}
		var body io.ReadCloser
		var err error
		if _, ok := held[a.Path]; ok {
			body, err = bs.Open(ctx, a.ObjectKey())
			if err != nil {
				return nil, domain.StorageError("read protected manifest", err)
			}
		} else {
			var current domain.Asset
			current, body, err = k.GetAsset(ctx, repo, a.Path)
			if err != nil {
				return nil, err
			}
			if current.SHA256 != a.SHA256 {
				body.Close()
				return nil, domain.Conflict("reference changed; preview again")
			}
		}
		defer body.Close()
		data, err := io.ReadAll(io.LimitReader(body, a.SizeBytes+1))
		if err != nil {
			return nil, domain.StorageError("read referenced manifest", err)
		}
		sum := sha256.Sum256(data)
		if int64(len(data)) != a.SizeBytes || hex.EncodeToString(sum[:]) != a.SHA256 {
			return nil, domain.Conflict("referenced manifest failed integrity verification")
		}
		return data, nil
	}
	src.List = func(prefix string, limit int) ([]domain.Asset, error) {
		var entries []domain.Asset
		err := k.walkAssetPages(ctx, repo.ID, prefix, min(limit, 200), func(a domain.Asset) (bool, error) {
			if strings.HasPrefix(a.Path, prefix) {
				entries = append(entries, a)
			}
			return len(entries) < limit, nil
		})
		return entries, err
	}
	report, ids, err := driver.InspectReferenceGraph(roots, src)
	if err != nil {
		return nil, err
	}
	if len(ids) > 0 {
		shared, repos, err := store.SharedReferences(ctx, repo.ID, ids)
		if err != nil {
			return nil, err
		}
		report.SharedBlobs, report.SharedRepositories = int64(len(shared)), repos
		if top := report.Topology; top != nil {
			for i, n := range top.Nodes {
				top.Nodes[i].SharedRepositories = shared[n.BlobID]
			}
		}
	}
	return &report, nil
}

func (k *Kernel) recoveryDependencies(ctx context.Context, repo domain.Repository, driver spi.FormatDriver, batch domain.RecoveryBatch) (*domain.ReferenceGraph, error) {
	inspector, ok := driver.(spi.ReferenceGraphInspector)
	if !ok {
		return nil, nil
	}
	roots := make([]domain.Asset, 0, len(batch.Files))
	for _, file := range batch.Files {
		b := file.Blob
		if b.PoolID != repo.PoolID {
			return nil, domain.Conflict("storage pool changed")
		}
		roots = append(roots, domain.Asset{RepoID: repo.ID, Path: file.Path, BlobID: b.ID, StorageKey: b.StorageKey, SHA256: b.SHA256, SizeBytes: b.SizeBytes, ContentType: file.ContentType})
	}
	return k.inspectDependencies(ctx, repo, inspector, roots, false, nil)
}

// Reading a graph must not depend on write policy. Like the extended deletion
// inventory it may reveal references outside a reader's path grants.
func (k *Kernel) AssetDependencies(ctx context.Context, p domain.Principal, id domain.RepoID, subject, name string) (*domain.ReferenceGraph, error) {
	if err := auth.RequireAdmin(p); err != nil {
		return nil, err
	}
	repo, err := k.store.GetRepository(ctx, id)
	if err != nil {
		return nil, err
	}
	driver, _ := k.formats.Get(repo.Format)
	resolver, named := driver.(spi.NamedReferenceResolver)
	graph, ok := driver.(spi.ReferenceGraphInspector)
	if !named || !ok || repo.Type != domain.RepoTypeHosted {
		return nil, domain.InvalidInput("dependency inventory unavailable")
	}
	path, valid := resolver.NamedReferencePath(subject, name)
	if !valid || !auth.ValidResourcePath(path) || !graph.IsReferenceRoot(path) {
		return nil, domain.InvalidInput("invalid named reference")
	}
	if err := k.auth.AuthorizeRepositoryScope(ctx, p, repo, domain.PermRead, k.AssetScope(repo, path, nil)); err != nil {
		return nil, err
	}
	a, err := k.store.GetAssetByPath(ctx, id, path)
	if err != nil {
		return nil, err
	}
	return k.inspectDependencies(ctx, repo, graph, []domain.Asset{a}, true, nil)
}
