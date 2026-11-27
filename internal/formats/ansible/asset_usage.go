package ansible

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
	return []spi.ClientSnippet{
		{Title: "ansible-galaxy collection install", Language: "bash", Content: "ansible-galaxy collection install --server " + spi.ShellQuote(spi.RepositoryURL(base, repo)+"/api/") + " " + spi.ShellQuote(artifact.Namespace+"."+artifact.Name+":"+artifact.Version)},
	}
}
