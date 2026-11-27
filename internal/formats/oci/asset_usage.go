package oci

import (
	"net/url"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (*Driver) AssetUsageSnippets(base string, repo domain.Repository, _ domain.Asset, artifact *domain.Artifact) []spi.ClientSnippet {
	if artifact == nil || artifact.Name == "" || artifact.Version == "" {
		return nil
	}
	host := extractRegistryHost(base)
	if host == "" {
		return nil
	}
	separator := ":"
	if strings.HasPrefix(artifact.Version, "sha256:") {
		separator = "@"
	}
	ref := spi.ShellQuote(host + "/" + repo.Name + "/" + artifact.Name + separator + artifact.Version)
	return []spi.ClientSnippet{
		{Title: "docker pull", Language: "bash", Content: "docker pull " + ref},
		{Title: "podman pull", Language: "bash", Content: "podman pull " + ref},
	}
}

// AssetDownloadPath uses the v2 protocol rather than the internal storage key.
func (*Driver) AssetDownloadPath(repo domain.Repository, asset domain.Asset, artifact *domain.Artifact) string {
	var route string
	if artifact != nil && artifact.Name != "" && artifact.Version != "" && strings.HasPrefix(asset.Path, "manifests/") {
		route = artifact.Name + "/manifests/" + artifact.Version
	} else if digest, ok := strings.CutPrefix(asset.Path, "blobs/"); ok && sha256HexRe.MatchString(digest) {
		// Layer blobs are keyed by digest across the whole repository.
		route = "assets/blobs/sha256:" + digest
	}
	if route == "" {
		return ""
	}
	return (&url.URL{Path: "/v2/" + repo.Name + "/" + route}).EscapedPath()
}
