package cocoapods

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
		{Title: "Podfile", Language: "ruby", Content: "source " + strconv.Quote(spi.RepositoryURL(base, repo)+"/") + "\npod " + strconv.Quote(artifact.Name) + ", " + strconv.Quote(artifact.Version)},
	}
}
