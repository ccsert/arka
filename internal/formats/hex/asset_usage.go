package hex

import (
	"strconv"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (*Driver) AssetUsageSnippets(base string, repo domain.Repository, _ domain.Asset, artifact *domain.Artifact) []spi.ClientSnippet {
	if artifact == nil || artifact.Name == "" || artifact.Version == "" {
		return nil
	}
	return []spi.ClientSnippet{
		{Title: "Configure Hex repository", Language: "bash", Content: "mix hex.repo add arka " + spi.ShellQuote(spi.RepositoryURL(base, repo))},
		{Title: "mix.exs", Language: "elixir", Content: "{:" + strconv.Quote(artifact.Name) + ", " + strconv.Quote("== "+artifact.Version) + ", repo: \"arka\"}"},
	}
}
