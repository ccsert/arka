package spi

import (
	"net/url"
	"strings"

	"github.com/ccsert/arka/internal/domain"
)

// AssetDownloadPath is the escaped repository-relative HTTP download route.
func AssetDownloadPath(repo domain.Repository, asset domain.Asset) string {
	path := url.URL{Path: "/repository/" + repo.Name + "/" + asset.Path}
	return path.EscapedPath()
}

func AssetDownloadURL(base string, repo domain.Repository, asset domain.Asset) string {
	return strings.TrimRight(base, "/") + AssetDownloadPath(repo, asset)
}

// ShellQuote renders one literal argument for a POSIX shell.
func ShellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

func CurlAssetSnippet(base string, repo domain.Repository, asset domain.Asset) ClientSnippet {
	return CurlDownloadSnippet(AssetDownloadURL(base, repo, asset))
}

func CurlDownloadSnippet(downloadURL string) ClientSnippet {
	return ClientSnippet{
		Title: "Download with curl", Language: "bash",
		Content: "curl -fLO --globoff -- " + ShellQuote(downloadURL),
	}
}
