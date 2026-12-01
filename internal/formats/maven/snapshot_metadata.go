package maven

import (
	"cmp"
	"path"
	"slices"
	"strings"

	"github.com/ccsert/arka/internal/domain"
)

type snapshotPartKey struct {
	extension  string
	classifier string
}

type snapshotMetadataEntry struct {
	build snapshotBuildKey
	value string
}

type snapshotMetadataInventory struct {
	dir    string
	latest snapshotBuildKey
	parts  map[snapshotPartKey]snapshotMetadataEntry
}

func compareSnapshotBuilds(a, b snapshotBuildKey) int {
	if a.timestamp != b.timestamp {
		return strings.Compare(a.timestamp, b.timestamp)
	}
	return cmp.Compare(a.number, b.number)
}

func (m *snapshotMetadataInventory) add(a domain.Asset) {
	if path.Dir(a.Path) != m.dir {
		return
	}
	build, part, ok := parseSnapshotPart(a, m.dir, path.Base(a.Path))
	if !ok || part.extension == "" {
		return
	}
	id := snapshotPartKey{extension: part.extension, classifier: part.classifier}
	if compareSnapshotBuilds(build, m.parts[id].build) > 0 {
		m.parts[id] = snapshotMetadataEntry{build: build, value: part.value}
	}
	if compareSnapshotBuilds(build, m.latest) > 0 {
		m.latest = build
	}
}

func (m *snapshotMetadataInventory) metadata() *MavenMetadata {
	group, artifact, _, _ := parseMetadataGAV(path.Join(path.Dir(m.dir), "maven-metadata.xml"))
	meta := &MavenMetadata{
		GroupID: group, ArtifactID: artifact, Version: path.Base(m.dir),
		Versioning: MavenVersioning{
			LastUpdated: strings.ReplaceAll(m.latest.timestamp, ".", ""),
			Snapshot:    &MavenSnapshot{Timestamp: m.latest.timestamp, BuildNumber: m.latest.number},
		},
	}
	for id, entry := range m.parts {
		meta.Versioning.SnapshotVersions = append(meta.Versioning.SnapshotVersions, MavenSnapshotVersion{
			Extension: id.extension, Classifier: id.classifier, Value: entry.value,
			Updated: strings.ReplaceAll(entry.build.timestamp, ".", ""),
		})
	}
	slices.SortFunc(meta.Versioning.SnapshotVersions, func(a, b MavenSnapshotVersion) int {
		if a.Extension != b.Extension {
			return strings.Compare(a.Extension, b.Extension)
		}
		return strings.Compare(a.Classifier, b.Classifier)
	})
	return meta
}
