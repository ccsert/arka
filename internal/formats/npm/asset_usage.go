package npm

import (
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (*Driver) AssetUsageSnippets(base string, repo domain.Repository, _ domain.Asset, artifact *domain.Artifact) []spi.ClientSnippet {
	if artifact == nil || artifact.Name == "" || artifact.Version == "" {
		return nil
	}
	name := artifact.Name
	if artifact.Namespace != "" {
		name = artifact.Namespace + "/" + name
	}
	ref := spi.ShellQuote(name + "@" + artifact.Version)
	registry := spi.ShellQuote(spi.RepositoryURL(base, repo) + "/")
	return []spi.ClientSnippet{
		{Title: "npm install", Language: "bash", Content: "npm install --registry=" + registry + " -- " + ref},
		{Title: "pnpm add", Language: "bash", Content: "pnpm add --registry=" + registry + " -- " + ref},
		{Title: "yarn add", Language: "bash", Description: "For Yarn Classic. For Yarn Berry, set npmRegistryServer in .yarnrc.yml first.", Content: "yarn add --registry " + registry + " " + ref},
	}
}
