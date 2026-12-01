package maven

import (
	"cmp"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

type snapshotPartKey struct {
	extension  string
	classifier string
}

type snapshotMetadataEntry struct {
	build snapshotBuildKey
	entry MavenSnapshotVersion
}

type snapshotMetadataInventory struct {
	dir    string
	latest snapshotBuildKey
	parts  map[snapshotPartKey]snapshotMetadataEntry
}

func newSnapshotMetadataInventory(metaPath string) *snapshotMetadataInventory {
	dir := path.Dir(metaPath)
	if !strings.HasSuffix(path.Base(dir), "-SNAPSHOT") || path.Dir(dir) == "." {
		return nil
	}
	return &snapshotMetadataInventory{dir: dir, parts: make(map[snapshotPartKey]snapshotMetadataEntry)}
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
	m.addEntry(build, MavenSnapshotVersion{
		Extension: part.extension, Classifier: part.classifier, Value: part.value,
		Updated: strings.ReplaceAll(build.timestamp, ".", ""),
	})
}

func (m *snapshotMetadataInventory) merge(meta *MavenMetadata) {
	version := path.Base(m.dir)
	if meta == nil {
		return
	}
	if metaVersion := strings.TrimSpace(meta.Version); metaVersion != "" && metaVersion != version {
		return
	}
	stem := strings.TrimSuffix(version, "SNAPSHOT")
	for _, entry := range meta.Versioning.SnapshotVersions {
		entry.Extension = strings.TrimSpace(entry.Extension)
		entry.Classifier = strings.TrimSpace(entry.Classifier)
		entry.Value = strings.TrimSpace(entry.Value)
		entry.Updated = strings.TrimSpace(entry.Updated)
		value, matches := strings.CutPrefix(entry.Value, stem)
		timestamp, number, ok := strings.Cut(value, "-")
		if !matches || !ok || entry.Extension == "" {
			continue
		}
		build, ok := parseSnapshotBuild(timestamp, number)
		if !ok {
			continue
		}
		if _, err := time.Parse(mavenLastUpdatedLayout, entry.Updated); err != nil {
			entry.Updated = strings.ReplaceAll(build.timestamp, ".", "")
		}
		m.addEntry(build, entry)
	}
}

func (m *snapshotMetadataInventory) addEntry(build snapshotBuildKey, entry MavenSnapshotVersion) {
	id := snapshotPartKey{extension: entry.Extension, classifier: entry.Classifier}
	current := m.parts[id]
	order := compareSnapshotBuilds(build, current.build)
	if order > 0 || order == 0 && entry.Updated > current.entry.Updated {
		m.parts[id] = snapshotMetadataEntry{build: build, entry: entry}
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
			Snapshot: &MavenSnapshot{Timestamp: m.latest.timestamp, BuildNumber: m.latest.number},
		},
	}
	for _, part := range m.parts {
		meta.Versioning.LastUpdated = max(meta.Versioning.LastUpdated, part.entry.Updated)
		meta.Versioning.SnapshotVersions = append(meta.Versioning.SnapshotVersions, part.entry)
	}
	slices.SortFunc(meta.Versioning.SnapshotVersions, func(a, b MavenSnapshotVersion) int {
		if a.Extension != b.Extension {
			return strings.Compare(a.Extension, b.Extension)
		}
		return strings.Compare(a.Classifier, b.Classifier)
	})
	return meta
}
