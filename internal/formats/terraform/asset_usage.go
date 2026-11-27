package terraform

import (
	"net/url"
	"strconv"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (*Driver) AssetUsageSnippets(base string, repo domain.Repository, asset domain.Asset, _ *domain.Artifact) []spi.ClientSnippet {
	p, err := parseRoute(asset.Path)
	if err != nil || p.operation != "asset" {
		return nil
	}
	if p.kind == "modules" {
		return []spi.ClientSnippet{{
			Title: "Terraform module", Language: "hcl",
			Content: "module \"arka_module\" {\n  source = " + hclString(spi.AssetDownloadURL(base, repo, asset)) + "\n}",
		}}
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return nil
	}
	return []spi.ClientSnippet{
		{
			Title: "Terraform required_providers", Language: "hcl",
			Description: "Configure this repository as the host's Terraform discovery endpoint first.",
			Content: "terraform {\n  required_providers {\n    " + p.coordinate.Name + " = {\n      source = " +
				hclString(u.Host+"/"+p.coordinate.Namespace+"/"+p.coordinate.Name) +
				"\n      version = " + hclString(p.coordinate.Version) + "\n    }\n  }\n}",
		},
		spi.CurlAssetSnippet(base, repo, asset),
	}
}

func hclString(value string) string {
	return strconv.Quote(strings.NewReplacer("${", "$${", "%{", "%%{").Replace(value))
}
