package conda

import (
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"path"
)

func (*Driver) AssetUsageSnippets(base string, repo domain.Repository, asset domain.Asset, artifact *domain.Artifact) []spi.ClientSnippet {
	if artifact == nil || artifact.Name == "" || artifact.Version == "" {
		return nil
	}
	root := spi.ShellQuote(spi.RepositoryURL(base, repo))
	ref := artifact.Name + "=" + artifact.Version
	if file, ok := identityFromFilename(path.Dir(asset.Path), path.Base(asset.Path)); ok && file.Build != "" {
		ref += "=" + file.Build
	}
	args := " -c " + root + " -- " + spi.ShellQuote(ref)
	return []spi.ClientSnippet{
		{Title: "conda install", Language: "bash", Content: "conda install" + args},
		{Title: "mamba install", Language: "bash", Content: "mamba install" + args},
	}
}
