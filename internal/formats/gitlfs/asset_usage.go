package gitlfs

import (
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (*Driver) AssetUsageSnippets(base string, repo domain.Repository, asset domain.Asset, _ *domain.Artifact) []spi.ClientSnippet {
	return []spi.ClientSnippet{
		spi.CurlAssetSnippet(base, repo, asset),
		{
			Title: "git lfs pull", Language: "bash",
			Description: "Run in the Git checkout containing the LFS pointer.",
			Content:     "git -c lfs.url=" + spi.ShellQuote(spi.RepositoryURL(base, repo)) + " lfs pull",
		},
	}
}
