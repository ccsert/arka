package nuget

import (
	"html"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (*Driver) AssetUsageSnippets(base string, repo domain.Repository, _ domain.Asset, artifact *domain.Artifact) []spi.ClientSnippet {
	if artifact == nil || artifact.Name == "" || artifact.Version == "" {
		return nil
	}
	index := spi.ShellQuote(endpoint(base, repo.Name) + "v3/index.json")
	return []spi.ClientSnippet{
		{Title: "dotnet add package", Language: "bash", Content: "dotnet add package " + spi.ShellQuote(artifact.Name) + " --version " + spi.ShellQuote(artifact.Version) + " --source " + index},
		{Title: "PackageReference", Language: "xml", Content: `<PackageReference Include="` + html.EscapeString(artifact.Name) + `" Version="` + html.EscapeString(artifact.Version) + `" />`},
	}
}
