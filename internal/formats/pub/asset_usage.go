package pub

import (
	"strconv"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (*Driver) AssetUsageSnippets(base string, repo domain.Repository, _ domain.Asset, artifact *domain.Artifact) []spi.ClientSnippet {
	if artifact == nil || artifact.Name == "" || artifact.Version == "" {
		return nil
	}
	root := spi.RepositoryURL(base, repo)
	env := "PUB_HOSTED_URL=" + spi.ShellQuote(root) + " "
	ref := spi.ShellQuote(artifact.Name + ":" + artifact.Version)
	return []spi.ClientSnippet{
		{Title: "dart pub add", Language: "bash", Content: env + "dart pub add " + ref},
		{Title: "flutter pub add", Language: "bash", Content: env + "flutter pub add " + ref},
		{Title: "pubspec.yaml", Language: "yaml", Content: "dependencies:\n  " + artifact.Name + ":\n    hosted: " + strconv.Quote(root) + "\n    version: " + strconv.Quote(artifact.Version)},
	}
}
