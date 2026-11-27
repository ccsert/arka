package apt

import (
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (*Driver) AssetUsageSnippets(base string, repo domain.Repository, asset domain.Asset, artifact *domain.Artifact) []spi.ClientSnippet {
	if artifact == nil || artifact.Name == "" || artifact.Version == "" {
		return nil
	}
	ref := artifact.Name
	if artifact.Namespace != "" && artifact.Namespace != "all" {
		ref += ":" + artifact.Namespace
	}
	return []spi.ClientSnippet{
		{Title: "apt-get install", Language: "bash", Description: "Configure this repository as an APT source first.", Content: "apt-get install -- " + spi.ShellQuote(ref+"="+artifact.Version)},
		spi.CurlAssetSnippet(base, repo, asset),
	}
}
