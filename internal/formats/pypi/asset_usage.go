package pypi

import (
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (*Driver) AssetUsageSnippets(base string, repo domain.Repository, _ domain.Asset, artifact *domain.Artifact) []spi.ClientSnippet {
	if artifact == nil || artifact.Name == "" || artifact.Version == "" {
		return nil
	}
	ref := spi.ShellQuote(artifact.Name + "==" + artifact.Version)
	index := spi.ShellQuote(spi.RepositoryURL(base, repo) + "/simple/")
	return []spi.ClientSnippet{
		{Title: "pip install", Language: "bash", Content: "pip install --index-url " + index + " -- " + ref},
		{Title: "uv pip install", Language: "bash", Content: "uv pip install --default-index " + index + " -- " + ref},
	}
}
