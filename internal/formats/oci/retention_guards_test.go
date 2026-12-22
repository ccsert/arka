package oci

import (
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
)

func TestRetentionGuardsScopeDigestToImage(t *testing.T) {
	digest := strings.Repeat("a", 64)
	var assets []domain.Asset
	for _, path := range []string{"manifests/tags/app/one", "manifests/tags/app/two", "manifests/tags/other/one", tagAliasPath("app", digest), globalManifestPrefix + digest} {
		assets = append(assets, domain.Asset{Path: path, SHA256: digest})
	}
	guards := New().RetentionGuards(assets, func(path string) bool { return path == assets[0].Path })
	if len(guards) != 3 || guards[assets[1].Path] != assets[0].Path || guards[assets[3].Path] != assets[0].Path {
		t.Fatal(guards)
	}
	global := New().RetentionGuards(assets, func(path string) bool { return path == assets[4].Path })
	if len(global) != len(assets) {
		t.Fatal(global)
	}
}
