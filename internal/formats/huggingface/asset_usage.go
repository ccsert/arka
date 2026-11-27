package huggingface

import (
	"net/url"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (*Driver) AssetUsageSnippets(base string, repo domain.Repository, asset domain.Asset, _ *domain.Artifact) []spi.ClientSnippet {
	f, ok := parseFile(strings.Split(asset.Path, "/"))
	if !ok {
		return nil
	}
	root := spi.RepositoryURL(base, repo)
	modelPath := (&url.URL{Path: "/" + f.id}).EscapedPath()
	return []spi.ClientSnippet{
		{
			Title: "hf download", Language: "bash",
			Content: "HF_ENDPOINT=" + spi.ShellQuote(root) + " hf download --revision " +
				spi.ShellQuote(f.revision) + " -- " + spi.ShellQuote(f.id) + " " + spi.ShellQuote(f.name),
		},
		{
			Title: "Clone Git metadata and use Arka for LFS", Language: "bash",
			Description: "For a model with a Git repository on Hugging Face and its LFS objects in Arka.",
			Content: "git clone --config lfs.url=" + spi.ShellQuote(root+modelPath+".git/info/lfs") +
				" -- " + spi.ShellQuote("https://huggingface.co"+modelPath),
		},
	}
}
