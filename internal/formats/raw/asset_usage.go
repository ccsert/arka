package raw

import (
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (*Driver) AssetUsageSnippets(base string, repo domain.Repository, asset domain.Asset, _ *domain.Artifact) []spi.ClientSnippet {
	return []spi.ClientSnippet{
		spi.CurlAssetSnippet(base, repo, asset),
		{Title: "Download with wget", Language: "bash", Content: "wget -- " + spi.ShellQuote(spi.AssetDownloadURL(base, repo, asset))},
	}
}
