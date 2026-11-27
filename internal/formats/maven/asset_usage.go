package maven

import (
	"encoding/xml"
	"fmt"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (*Driver) AssetUsageSnippets(base string, repo domain.Repository, asset domain.Asset, a *domain.Artifact) []spi.ClientSnippet {
	download := spi.CurlAssetSnippet(base, repo, asset)
	if a == nil || a.Namespace == "" || a.Name == "" || a.Version == "" {
		return []spi.ClientSnippet{download}
	}
	xmlText := func(s string) string {
		var escaped strings.Builder
		_ = xml.EscapeText(&escaped, []byte(s))
		return escaped.String()
	}
	ref := a.Namespace + ":" + a.Name + ":" + a.Version
	kotlin := strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "$", "\\$", "\n", "\\n", "\r", "\\r").Replace(ref)
	groovy := strings.NewReplacer("\\", "\\\\", "'", "\\'", "\n", "\\n", "\r", "\\r").Replace(ref)
	return []spi.ClientSnippet{
		{Title: "Maven dependency", Language: "xml", Content: fmt.Sprintf(
			"<dependency>\n  <groupId>%s</groupId>\n  <artifactId>%s</artifactId>\n  <version>%s</version>\n</dependency>",
			xmlText(a.Namespace), xmlText(a.Name), xmlText(a.Version))},
		{Title: "Gradle Kotlin DSL", Language: "kotlin", Content: "implementation(\"" + kotlin + "\")"},
		{Title: "Gradle Groovy", Language: "groovy", Content: "implementation '" + groovy + "'"},
		download,
	}
}
