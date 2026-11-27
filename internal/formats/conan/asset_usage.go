package conan

import (
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (*Driver) AssetUsageSnippets(_ string, _ domain.Repository, asset domain.Asset, artifact *domain.Artifact) []spi.ClientSnippet {
	if artifact == nil || artifact.Name == "" || artifact.Version == "" {
		return nil
	}
	ref := artifact.Name + "/" + artifact.Version
	if user, channel, ok := strings.Cut(artifact.Namespace, "/"); ok && user != "" && user != "_" && channel != "" && channel != "_" {
		ref += "@" + artifact.Namespace
	}
	if parsed, err := parseConanRoute(asset.Path); err == nil && parsed.rrev != "" {
		ref += "#" + parsed.rrev
	}
	return []spi.ClientSnippet{
		{Title: "conan install", Language: "bash", Description: "Configure the arka remote first.", Content: "conan install --remote=arka --requires=" + spi.ShellQuote(ref)},
		{Title: "conanfile.txt", Language: "ini", Content: "[requires]\n" + ref},
	}
}
