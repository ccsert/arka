package core

import (
	"context"
	"io"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (k *Kernel) AssetUsageSnippets(repo domain.Repository, asset domain.Asset, artifact *domain.Artifact) []spi.ClientSnippet {
	if k.formats != nil {
		driver, _ := k.formats.Get(repo.Format)
		if provider, ok := driver.(spi.AssetUsageProvider); ok {
			if snippets := provider.AssetUsageSnippets(k.BaseURL(), repo, asset, artifact); len(snippets) != 0 {
				return snippets
			}
		}
	}
	return []spi.ClientSnippet{spi.CurlDownloadSnippet(k.BaseURL() + k.AssetDownloadPath(repo, asset, artifact))}
}

func (k *Kernel) AssetDownloadPath(repo domain.Repository, asset domain.Asset, artifact *domain.Artifact) string {
	if k.formats != nil {
		driver, _ := k.formats.Get(repo.Format)
		if provider, ok := driver.(spi.AssetDownloadPathProvider); ok {
			if route := provider.AssetDownloadPath(repo, asset, artifact); route != "" {
				return route
			}
		}
	}
	return spi.AssetDownloadPath(repo, asset)
}

// AssetFacts resolves optional metadata without proxy fetches. The companion
// has its own grant and download policy, independent of the selected archive.
func (k *Kernel) AssetFacts(ctx context.Context, repo domain.Repository, asset domain.Asset, art domain.Artifact, check func(auth.ResourceScope) bool) spi.AssetFacts {
	if k.formats == nil || check == nil {
		return spi.AssetFacts{}
	}
	driver, _ := k.formats.Get(repo.Format)
	provider, ok := driver.(spi.AssetFactsProvider)
	if !ok {
		return spi.AssetFacts{}
	}
	return provider.AssetFacts(asset, art, func(path string) []byte {
		if !auth.ValidResourcePath(path) || !check(k.AssetScope(repo, path, nil)) {
			return nil
		}
		meta, body, err := k.GetAsset(k.ProtocolAssetContext(ctx, repo, path), repo, path)
		if err != nil {
			return nil
		}
		defer body.Close()
		const maxSize = 8 << 20
		if meta.SizeBytes > maxSize {
			return nil
		}
		raw, err := io.ReadAll(io.LimitReader(body, maxSize+1))
		if err != nil || int64(len(raw)) != meta.SizeBytes {
			return nil
		}
		return raw
	})
}
