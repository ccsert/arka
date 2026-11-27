package alpine

import (
	"path"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (*Driver) AssetUsageSnippets(base string, repo domain.Repository, asset domain.Asset, artifact *domain.Artifact) []spi.ClientSnippet {
	if artifact == nil || artifact.Name == "" || artifact.Version == "" {
		return nil
	}
	channel := path.Dir(path.Dir(asset.Path))
	if channel == "." {
		channel = defaultPrefix
	}
	root := spi.ShellQuote(spi.RepositoryURL(base, repo) + "/" + channel)
	return []spi.ClientSnippet{
		{Title: "apk add", Language: "bash", Content: "apk add --repository " + root + " -- " + spi.ShellQuote(artifact.Name+"="+artifact.Version)},
	}
}
