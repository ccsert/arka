package cargo

import (
	"strconv"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (*Driver) AssetUsageSnippets(_ string, _ domain.Repository, _ domain.Asset, artifact *domain.Artifact) []spi.ClientSnippet {
	if artifact == nil || artifact.Name == "" || artifact.Version == "" {
		return nil
	}
	ref := spi.ShellQuote(artifact.Name + "@=" + artifact.Version)
	return []spi.ClientSnippet{
		{Title: "cargo add", Language: "bash", Description: "Configure the arka registry first.", Content: "cargo add --registry arka -- " + ref},
		{Title: "Cargo.toml", Language: "toml", Description: "Add this entry under [dependencies].", Content: strconv.Quote(artifact.Name) + " = { version = " + strconv.Quote("="+artifact.Version) + ", registry = \"arka\" }"},
	}
}
