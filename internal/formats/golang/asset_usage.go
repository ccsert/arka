package golang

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
		{Title: "go get", Language: "bash", Content: "GOPROXY=" + spi.ShellQuote(spi.RepositoryURL(base, repo)) + " go get " + spi.ShellQuote(artifact.Namespace+"@"+artifact.Version)},
	}
}
