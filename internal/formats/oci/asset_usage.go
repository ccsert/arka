package oci

import (
	"net/url"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (*Driver) AssetUsageSnippets(base string, repo domain.Repository, asset domain.Asset, artifact *domain.Artifact) []spi.ClientSnippet {
	if asset.RoleOverride == string(spi.Evidence) || artifact == nil || artifact.Name == "" || artifact.Version == "" {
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
	image := host + "/" + repo.Name + "/" + artifact.Name
	ref := spi.ShellQuote(image + separator + artifact.Version)
	snippets := []spi.ClientSnippet{
		{Title: "docker pull", Language: "bash", Content: "docker pull " + ref},
		{Title: "podman pull", Language: "bash", Content: "podman pull " + ref},
	}
	if _, manifest := parseManifestKey(asset.Path); manifest && sha256HexRe.MatchString(asset.SHA256) {
		snippets = append(snippets, spi.ClientSnippet{
			Title: "oras discover", Language: "bash",
			Content: "oras discover --distribution-spec v1.1-referrers-api " + spi.ShellQuote(image+"@sha256:"+asset.SHA256),
		})
	}
	return snippets
}

// AssetDownloadPath uses the v2 protocol rather than the internal storage key.
func (*Driver) AssetDownloadPath(repo domain.Repository, asset domain.Asset, artifact *domain.Artifact) string {
	var route string
	// List and tree rows need no separate artifact lookup. Only an exact
	// named tag or manifest key carries both the image and the reference.
	if key, ok := parseManifestKey(asset.Path); ok && (key.kind == tagManifestPrefix || key.kind == namedManifestPrefix || key.kind == tagAliasSegment) {
		route = key.image + "/manifests/" + key.ref
	} else if artifact != nil && artifact.Name != "" && artifact.Version != "" && strings.HasPrefix(asset.Path, "manifests/") {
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
