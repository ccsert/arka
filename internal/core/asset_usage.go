package core

import (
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
