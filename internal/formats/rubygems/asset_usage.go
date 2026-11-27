package rubygems

import (
	"strconv"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (*Driver) AssetUsageSnippets(base string, repo domain.Repository, _ domain.Asset, artifact *domain.Artifact) []spi.ClientSnippet {
	if artifact == nil || artifact.Name == "" || artifact.Version == "" {
		return nil
	}
	root := spi.RepositoryURL(base, repo) + "/"
	return []spi.ClientSnippet{
		{Title: "gem install", Language: "bash", Content: "gem install --clear-sources --source " + spi.ShellQuote(root) + " --version " + spi.ShellQuote(artifact.Version) + " -- " + spi.ShellQuote(artifact.Name)},
		{Title: "Gemfile", Language: "ruby", Content: "source " + strconv.Quote(root) + " do\n  gem " + strconv.Quote(artifact.Name) + ", " + strconv.Quote(artifact.Version) + "\nend"},
	}
}
