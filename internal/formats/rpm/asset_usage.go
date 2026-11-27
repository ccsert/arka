package rpm

import (
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (*Driver) AssetUsageSnippets(base string, repo domain.Repository, asset domain.Asset, artifact *domain.Artifact) []spi.ClientSnippet {
	if artifact == nil || artifact.Name == "" || artifact.Version == "" {
		return nil
	}
	download := spi.ShellQuote(spi.AssetDownloadURL(base, repo, asset))
	return []spi.ClientSnippet{
		{Title: "dnf install", Language: "bash", Content: "dnf install " + download},
		{Title: "yum install", Language: "bash", Content: "yum install " + download},
	}
}
