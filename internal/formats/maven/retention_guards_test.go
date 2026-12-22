package maven

import (
	"testing"

	"github.com/ccsert/arka/internal/domain"
)

func TestRetentionGuardsMetadataAndSnapshotBoundaries(t *testing.T) {
	const dir = "com/acme/lib/2-SNAPSHOT/"
	const stem = dir + "lib-2-20261222.010000-1"
	assets := []domain.Asset{{Path: stem + ".jar"}, {Path: stem + ".jar.sha256"}, {Path: stem + ".asc"}, {Path: dir + "lib-2-20261222.020000-2.jar"}, {Path: dir + "maven-metadata.xml"}, {Path: "other/lib/2-SNAPSHOT/lib-2-20261222.010000-1.jar"}}
	guards := New().RetentionGuards(assets, func(p string) bool { return p == assets[1].Path })
	if len(guards) != 3 || guards[assets[0].Path] != assets[1].Path || guards[assets[2].Path] != assets[1].Path {
		t.Fatal(guards)
	}
	guards = New().RetentionGuards(assets, func(p string) bool { return p == assets[4].Path })
	if len(guards) != 5 || guards[assets[3].Path] != assets[4].Path {
		t.Fatal(guards)
	}
}
