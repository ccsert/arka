package maven

import (
	"context"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

var timestampedSnapshot = regexp.MustCompile(`^(\d{8}\.\d{6})-(\d+)([-.].+)$`)

type snapshotBuildKey struct {
	timestamp string
	number    uint64
}

type snapshotPart struct {
	asset      domain.Asset
	extension  string
	classifier string
	value      string
}

type snapshotDirectory struct {
	builds   map[snapshotBuildKey][]snapshotPart
	sidecars []domain.Asset
}

func (*Driver) RetentionGrouping() domain.RetentionGrouping { return domain.RetentionBySnapshotBuild }

func (d *Driver) PlanRetention(_ context.Context, input spi.RetentionInput) (spi.RetentionPlan, error) {
	plan := spi.RetentionPlan{Summary: domain.RetentionSemanticSummary{Grouping: d.RetentionGrouping()}}
	dirs := make(map[string]*snapshotDirectory)
	for _, asset := range input.Assets {
		dir, file := path.Dir(asset.Path), path.Base(asset.Path)
		_, checksum, metadata := splitMetadataRequest(asset.Path)
		if !strings.HasSuffix(path.Base(dir), "-SNAPSHOT") || path.Dir(dir) == "." {
			if !metadata {
				plan.Unmanaged = append(plan.Unmanaged, asset)
			}
			continue
		}
		state := dirs[dir]
		if state == nil {
			state = &snapshotDirectory{builds: make(map[snapshotBuildKey][]snapshotPart)}
			dirs[dir] = state
		}
		if metadata {
			if checksum != "" {
				state.sidecars = append(state.sidecars, asset)
			}
			continue
		}
		if key, part, ok := parseSnapshotPart(asset, dir, file); ok {
			state.builds[key] = append(state.builds[key], part)
		}
	}
	for dir, state := range dirs {
		var keys []snapshotBuildKey
		for key := range state.builds {
			keys = append(keys, key)
		}
		slices.SortFunc(keys, func(a, b snapshotBuildKey) int { return compareSnapshotBuilds(b, a) })
		var retained []snapshotBuildKey
		changed := false
		var keep func([]domain.Asset) bool
		if input.NewKeepCheck != nil {
			keep = input.NewKeepCheck()
		}
		for i, key := range keys {
			parts := state.builds[key]
			remove := i >= input.KeepLastVersions
			if keep != nil {
				group := make([]domain.Asset, len(parts))
				for i, part := range parts {
					group[i] = part.asset
				}
				remove = !keep(group)
			}
			for _, part := range parts {
				if !input.Eligible(part.asset) {
					remove = false
					break
				}
			}
			if !remove {
				retained = append(retained, key)
				plan.Summary.RetainedGroups++
				continue
			}
			changed = true
			plan.Summary.DeletedGroups++
			for _, part := range parts {
				plan.Delete = append(plan.Delete, part.asset)
			}
		}
		// Remote metadata stays authoritative for a cache whose local builds are partial.
		if changed && input.Repository.Type == domain.RepoTypeHosted {
			replacements, err := state.refreshMetadata(dir, retained, input.Now)
			if err != nil {
				return spi.RetentionPlan{}, err
			}
			plan.Replacements = append(plan.Replacements, replacements...)
		}
	}
	return plan, nil
}

func parseSnapshotPart(asset domain.Asset, dir, file string) (snapshotBuildKey, snapshotPart, bool) {
	part := snapshotPart{asset: asset}
	baseVersion := path.Base(dir)
	artifact := path.Base(path.Dir(dir))
	stem := strings.TrimSuffix(baseVersion, "SNAPSHOT")
	rest, ok := strings.CutPrefix(file, artifact+"-"+stem)
	if !ok {
		return snapshotBuildKey{}, part, false
	}
	match := timestampedSnapshot.FindStringSubmatch(rest)
	if match == nil {
		return snapshotBuildKey{}, part, false
	}
	key, ok := parseSnapshotBuild(match[1], match[2])
	if !ok {
		return snapshotBuildKey{}, part, false
	}
	if _, _, checksum := splitChecksumSuffix(file); checksum || strings.HasSuffix(file, ".asc") {
		return key, part, true
	}
	classifier, extension, valid := strings.Cut(match[3], ".")
	if valid && extension != "" {
		part.classifier, part.extension = strings.TrimPrefix(classifier, "-"), extension
		part.value = stem + match[1] + "-" + match[2]
	}
	return key, part, true
}

func parseSnapshotBuild(timestamp, build string) (snapshotBuildKey, bool) {
	const layout = "20060102.150405"
	if parsed, err := time.Parse(layout, timestamp); err != nil || parsed.Format(layout) != timestamp {
		return snapshotBuildKey{}, false
	}
	number, err := strconv.ParseUint(build, 10, 64)
	if err != nil || number == 0 {
		return snapshotBuildKey{}, false
	}
	return snapshotBuildKey{timestamp: timestamp, number: number}, true
}

func (d *snapshotDirectory) refreshMetadata(dir string, retained []snapshotBuildKey, now time.Time) ([]spi.RetentionReplacement, error) {
	group, artifact, _, _ := parseMetadataGAV(path.Join(path.Dir(dir), "maven-metadata.xml"))
	updated := now.UTC().Format(mavenLastUpdatedLayout)
	meta := &MavenMetadata{GroupID: group, ArtifactID: artifact, Version: path.Base(dir), Versioning: MavenVersioning{LastUpdated: updated}}
	if len(retained) > 0 {
		meta.Versioning.Snapshot = &MavenSnapshot{Timestamp: retained[0].timestamp, BuildNumber: retained[0].number}
	}
	seen := make(map[[2]string]bool)
	for _, key := range retained {
		for _, part := range d.builds[key] {
			id := [2]string{part.extension, part.classifier}
			if part.extension == "" || seen[id] {
				continue
			}
			seen[id] = true
			meta.Versioning.SnapshotVersions = append(meta.Versioning.SnapshotVersions, MavenSnapshotVersion{
				Extension: part.extension, Classifier: part.classifier, Value: part.value, Updated: strings.ReplaceAll(key.timestamp, ".", ""),
			})
		}
	}
	raw, err := MarshalMavenMetadata(meta)
	if err != nil {
		return nil, err
	}
	result := []spi.RetentionReplacement{{Path: path.Join(dir, "maven-metadata.xml"), ContentType: "application/xml", Data: raw}}
	for _, sidecar := range d.sidecars {
		_, algo, _ := splitChecksumSuffix(sidecar.Path)
		result = append(result, spi.RetentionReplacement{Path: sidecar.Path, ContentType: "text/plain", Data: []byte(metadataChecksum(raw, algo))})
	}
	return result, nil
}

// A pinned part retains its entire timestamped build. A pinned metadata file
// also prevents rewriting its snapshot directory when another build expires.
func (*Driver) RetentionGuards(assets []domain.Asset, protected func(string) bool) map[string]string {
	type unit struct {
		dir string
		key snapshotBuildKey
	}
	groups := make(map[unit]string)
	metadata := make(map[string]string)
	guards := make(map[string]string)
	for _, a := range assets {
		if !protected(a.Path) {
			continue
		}
		guards[a.Path] = a.Path
		dir := path.Dir(a.Path)
		if !strings.HasSuffix(dir, "-SNAPSHOT") {
			continue
		}
		if _, _, ok := splitMetadataRequest(a.Path); ok {
			metadata[dir] = a.Path
		} else if key, _, ok := parseSnapshotPart(a, dir, path.Base(a.Path)); ok {
			groups[unit{dir, key}] = a.Path
		}
	}
	if len(metadata) == 0 && len(groups) == 0 {
		return guards
	}
	for _, a := range assets {
		if guards[a.Path] != "" {
			continue
		}
		dir := path.Dir(a.Path)
		if !strings.HasSuffix(dir, "-SNAPSHOT") {
			continue
		}
		if anchor := metadata[dir]; anchor != "" {
			guards[a.Path] = anchor
			continue
		}
		if key, _, ok := parseSnapshotPart(a, dir, path.Base(a.Path)); ok {
			if anchor := groups[unit{dir, key}]; anchor != "" {
				guards[a.Path] = anchor
			}
		}
	}
	return guards
}
