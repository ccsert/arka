package ohpm

import (
	"strconv"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (*Driver) AssetUsageSnippets(base string, repo domain.Repository, _ domain.Asset, artifact *domain.Artifact) []spi.ClientSnippet {
	if artifact == nil || artifact.Name == "" || artifact.Version == "" {
		return nil
	}
	name := artifact.Name
	if artifact.Namespace != "" {
		name = "@" + artifact.Namespace + "/" + name
	}
	return []spi.ClientSnippet{
		{Title: "ohpm install", Language: "bash", Content: "ohpm install --registry " + spi.ShellQuote(spi.RepositoryURL(base, repo)) + " " + spi.ShellQuote(name+"@"+artifact.Version)},
		{Title: "oh-package.json5", Language: "json", Content: `{"dependencies": {` + strconv.Quote(name) + ": " + strconv.Quote(artifact.Version) + "}}"},
	}
}
