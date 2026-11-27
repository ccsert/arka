package cran

import (
	"strconv"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (*Driver) AssetUsageSnippets(base string, repo domain.Repository, asset domain.Asset, artifact *domain.Artifact) []spi.ClientSnippet {
	if artifact == nil || artifact.Name == "" || artifact.Version == "" {
		return nil
	}
	root := spi.RepositoryURL(base, repo)
	return []spi.ClientSnippet{
		{Title: "install.packages", Language: "r", Content: "install.packages(" + strconv.Quote(spi.AssetDownloadURL(base, repo, asset)) + ", repos = NULL, type = \"source\")"},
		{Title: "Install from the repository index", Language: "r", Description: "Install the current release.", Content: "install.packages(" + strconv.Quote(artifact.Name) + ", repos = " + strconv.Quote(root) + ")"},
	}
}
