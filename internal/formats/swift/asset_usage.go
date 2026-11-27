package swift

import (
	"strconv"
	"strings"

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
		{Title: "Configure Swift registry", Language: "bash", Content: "swift package-registry set --scope " + spi.ShellQuote(artifact.Namespace) + " " + spi.ShellQuote(spi.RepositoryURL(base, repo))},
		{Title: "Package.swift", Language: "swift", Content: ".package(id: " + strconv.Quote(artifact.Namespace+"."+artifact.Name) + ", from: " + strconv.Quote(artifact.Version) + ")"},
	}
}

func (d *Driver) AssetDownloadPath(repo domain.Repository, asset domain.Asset, _ *domain.Artifact) string {
	stored, coordinate, err := d.ParsePath(asset.Path)
	if err != nil || coordinate == nil || !strings.HasPrefix(stored, "packages/") || coordinate.Version == "" {
		return ""
	}
	switch {
	case strings.HasSuffix(stored, ".zip"):
		asset.Path = releasePath(coordinate) + ".zip"
	case strings.HasSuffix(stored, "/Package.swift"):
		asset.Path = releasePath(coordinate) + "/Package.swift"
	default:
		asset.Path = releasePath(coordinate)
	}
	return spi.AssetDownloadPath(repo, asset)
}
