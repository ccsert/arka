package composer

import (
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (*Driver) AssetUsageSnippets(base string, repo domain.Repository, _ domain.Asset, artifact *domain.Artifact) []spi.ClientSnippet {
	if artifact == nil || artifact.Name == "" || artifact.Version == "" {
		return nil
	}
	if artifact.Namespace == "" {
		return nil
	}
	ref := spi.ShellQuote(artifact.Namespace + "/" + artifact.Name + ":" + artifact.Version)
	return []spi.ClientSnippet{
		{Title: "composer require", Language: "bash", Content: "composer config repositories.arka composer " + spi.ShellQuote(repositoryURL(base, repo)) + " && composer require -- " + ref},
	}
}
