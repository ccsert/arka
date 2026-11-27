package helm

import (
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (*Driver) AssetUsageSnippets(base string, repo domain.Repository, _ domain.Asset, artifact *domain.Artifact) []spi.ClientSnippet {
	if artifact == nil || artifact.Name == "" || artifact.Version == "" {
		return nil
	}
	root := spi.ShellQuote(spi.RepositoryURL(base, repo))
	version := spi.ShellQuote(artifact.Version)
	name := spi.ShellQuote(artifact.Name)
	return []spi.ClientSnippet{
		{Title: "helm install", Language: "bash", Content: "helm install --generate-name --repo " + root + " --version " + version + " -- " + name},
		{Title: "helm pull", Language: "bash", Content: "helm pull --repo " + root + " --version " + version + " -- " + name},
	}
}
