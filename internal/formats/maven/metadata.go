package maven

import (
	"bytes"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

const mavenLastUpdatedLayout = "20060102150405"

// MavenMetadata represents an Apache Maven 2 maven-metadata.xml document.
type MavenMetadata struct {
	XMLName    xml.Name        `xml:"metadata"`
	GroupID    string          `xml:"groupId,omitempty"`
	ArtifactID string          `xml:"artifactId,omitempty"`
	Version    string          `xml:"version,omitempty"`
	Versioning MavenVersioning `xml:"versioning"`
}

// MavenVersioning holds the <versioning> element inside maven-metadata.xml.
type MavenVersioning struct {
	Latest           string                 `xml:"latest,omitempty"`
	Release          string                 `xml:"release,omitempty"`
	Versions         []string               `xml:"versions>version,omitempty"`
	LastUpdated      string                 `xml:"lastUpdated,omitempty"`
	Snapshot         *MavenSnapshot         `xml:"snapshot,omitempty"`
	SnapshotVersions []MavenSnapshotVersion `xml:"snapshotVersions>snapshotVersion,omitempty"`
}

type MavenSnapshot struct {
	Timestamp   string `xml:"timestamp"`
	BuildNumber uint64 `xml:"buildNumber"`
}

type MavenSnapshotVersion struct {
	Classifier string `xml:"classifier,omitempty"`
	Extension  string `xml:"extension"`
	Value      string `xml:"value"`
	Updated    string `xml:"updated"`
}

// ParseMavenMetadata parses raw maven-metadata.xml bytes into a MavenMetadata struct.
func ParseMavenMetadata(raw []byte) (*MavenMetadata, error) {
	var meta MavenMetadata
	if err := xml.Unmarshal(raw, &meta); err != nil {
		return nil, fmt.Errorf("parse maven-metadata.xml: %w", err)
	}
	meta.GroupID = strings.TrimSpace(meta.GroupID)
	meta.ArtifactID = strings.TrimSpace(meta.ArtifactID)
	meta.Version = strings.TrimSpace(meta.Version)
	meta.Versioning.Latest = strings.TrimSpace(meta.Versioning.Latest)
	meta.Versioning.Release = strings.TrimSpace(meta.Versioning.Release)
	meta.Versioning.LastUpdated = strings.TrimSpace(meta.Versioning.LastUpdated)
	cleaned := make([]string, 0, len(meta.Versioning.Versions))
	for _, v := range meta.Versioning.Versions {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}
	meta.Versioning.Versions = cleaned
	return &meta, nil
}

// MarshalMavenMetadata serializes a MavenMetadata document with a standard XML header.
func MarshalMavenMetadata(meta *MavenMetadata) ([]byte, error) {
	if meta == nil {
		return nil, fmt.Errorf("maven metadata cannot be nil")
	}
	body, err := xml.MarshalIndent(meta, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal maven-metadata.xml: %w", err)
	}
	var buf bytes.Buffer
	buf.WriteString(xml.Header)
	buf.Write(body)
	buf.WriteByte('\n')
	return buf.Bytes(), nil
}

// GenerateMavenMetadata constructs artifact-level Maven metadata from stored assets
// located under the GAV prefix (<groupPath>/<artifactId>/<version>/<filename>).
func GenerateMavenMetadata(groupID, artifactID string, assets []domain.Asset) *MavenMetadata {
	inventory := newMetadataInventory(groupID, artifactID)
	for _, asset := range assets {
		inventory.add(asset)
	}
	return inventory.metadata(groupID, artifactID)
}

type metadataInventory struct {
	prefix   string
	versions map[string]struct{}
	maxTime  time.Time
}

func newMetadataInventory(groupID, artifactID string) metadataInventory {
	return metadataInventory{prefix: metadataPrefixForGAV(groupID, artifactID), versions: make(map[string]struct{})}
}

func (m *metadataInventory) add(asset domain.Asset) {
	p := strings.TrimLeft(asset.Path, "/")
	if m.prefix != "" {
		var ok bool
		p, ok = strings.CutPrefix(p, m.prefix)
		if !ok {
			return
		}
	}
	ver, file, ok := strings.Cut(p, "/")
	if !ok || ver == "" || file == "" || strings.HasPrefix(ver, ".") || strings.Contains(file, "/") {
		return
	}
	m.versions[ver] = struct{}{}
	ts := asset.UpdatedAt
	if ts.IsZero() {
		ts = asset.CreatedAt
	}
	if ts.After(m.maxTime) {
		m.maxTime = ts
	}
}

// An artifact ID can itself end in -SNAPSHOT. In that ambiguous layout, only
// canonical files of a child version provide evidence for artifact metadata.
func (m *metadataInventory) matchesArtifactLayout(artifactID, assetPath string) bool {
	rel, underPrefix := strings.CutPrefix(assetPath, m.prefix)
	version, file, hasFile := strings.Cut(rel, "/")
	if !underPrefix || !hasFile || strings.Contains(file, "/") || isChecksumFile(file) || strings.HasSuffix(file, ".asc") {
		return false
	}
	rest, matches := strings.CutPrefix(file, artifactID+"-"+version)
	classifier, extension, hasExtension := strings.Cut(rest, ".")
	if matches && hasExtension && extension != "" && (classifier == "" || len(classifier) > 1 && classifier[0] == '-') {
		return true
	}
	if !isSnapshotVersion(version) {
		return false
	}
	_, part, ok := parseSnapshotPart(domain.Asset{}, path.Dir(assetPath), file)
	return ok && part.extension != ""
}

func (m *metadataInventory) metadata(groupID, artifactID string) *MavenMetadata {
	versions := sortedUniqueVersions(m.versions)
	latest, release := computeLatestAndRelease(versions)

	var lastUpdated string
	if !m.maxTime.IsZero() {
		lastUpdated = m.maxTime.UTC().Format(mavenLastUpdatedLayout)
	} else if len(versions) > 0 {
		lastUpdated = time.Now().UTC().Format(mavenLastUpdatedLayout)
	}

	return &MavenMetadata{
		GroupID:    groupID,
		ArtifactID: artifactID,
		Versioning: MavenVersioning{
			Latest:      latest,
			Release:     release,
			Versions:    versions,
			LastUpdated: lastUpdated,
		},
	}
}

// MergeMavenMetadata combines multiple MavenMetadata documents (e.g. from Group members
// or explicit + generated hosted metadata), deduplicating and sorting <versions> and
// recomputing combined <latest>, <release>, and <lastUpdated>.
func MergeMavenMetadata(docs ...*MavenMetadata) *MavenMetadata {
	var groupID, artifactID, maxLastUpdated string
	versionSet := make(map[string]struct{})

	for _, doc := range docs {
		if doc == nil {
			continue
		}
		if groupID == "" && doc.GroupID != "" {
			groupID = strings.TrimSpace(doc.GroupID)
		}
		if artifactID == "" && doc.ArtifactID != "" {
			artifactID = strings.TrimSpace(doc.ArtifactID)
		}
		if lu := strings.TrimSpace(doc.Versioning.LastUpdated); lu != "" && lu > maxLastUpdated {
			maxLastUpdated = lu
		}
		for _, v := range doc.Versioning.Versions {
			if trimmed := strings.TrimSpace(v); trimmed != "" {
				versionSet[trimmed] = struct{}{}
			}
		}
		if len(doc.Versioning.Versions) == 0 {
			if v := strings.TrimSpace(doc.Versioning.Latest); v != "" {
				versionSet[v] = struct{}{}
			}
			if v := strings.TrimSpace(doc.Versioning.Release); v != "" {
				versionSet[v] = struct{}{}
			}
		}
	}

	versions := sortedUniqueVersions(versionSet)
	latest, release := computeLatestAndRelease(versions)
	if maxLastUpdated == "" && len(versions) > 0 {
		maxLastUpdated = time.Now().UTC().Format(mavenLastUpdatedLayout)
	}

	return &MavenMetadata{
		GroupID:    groupID,
		ArtifactID: artifactID,
		Versioning: MavenVersioning{
			Latest:      latest,
			Release:     release,
			Versions:    versions,
			LastUpdated: maxLastUpdated,
		},
	}
}

func splitMetadataRequest(cleanPath string) (metaPath, checksumAlgo string, ok bool) {
	if path.Base(cleanPath) == "maven-metadata.xml" {
		return cleanPath, "", true
	}
	if basePath, algo, isSum := splitChecksumSuffix(cleanPath); isSum && path.Base(basePath) == "maven-metadata.xml" {
		return basePath, algo, true
	}
	return "", "", false
}

func parseMetadataGAV(metaPath string) (groupID, artifactID, prefix string, ok bool) {
	dir := path.Dir(strings.TrimLeft(metaPath, "/"))
	if dir == "" || dir == "." || dir == "/" {
		return "", "", "", false
	}
	segs := strings.Split(dir, "/")
	if len(segs) == 1 {
		return "", segs[0], dir + "/", true
	}
	return strings.Join(segs[:len(segs)-1], "."), segs[len(segs)-1], dir + "/", true
}

func metadataPrefixForGAV(groupID, artifactID string) string {
	g := strings.Trim(strings.ReplaceAll(strings.TrimSpace(groupID), ".", "/"), "/")
	a := strings.Trim(strings.TrimSpace(artifactID), "/")
	switch {
	case g != "" && a != "":
		return g + "/" + a + "/"
	case a != "":
		return a + "/"
	case g != "":
		return g + "/"
	default:
		return ""
	}
}

func isSnapshotVersion(v string) bool {
	return strings.HasSuffix(strings.ToUpper(strings.TrimSpace(v)), "-SNAPSHOT")
}

func computeLatestAndRelease(sortedVersions []string) (latest, release string) {
	if len(sortedVersions) == 0 {
		return "", ""
	}
	latest = sortedVersions[len(sortedVersions)-1]
	for i := len(sortedVersions) - 1; i >= 0; i-- {
		if !isSnapshotVersion(sortedVersions[i]) {
			release = sortedVersions[i]
			break
		}
	}
	return latest, release
}

func sortedUniqueVersions(set map[string]struct{}) []string {
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for v := range set {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		return compareMavenVersions(out[i], out[j]) < 0
	})
	return out
}

// compareMavenVersions orders Maven versions with numeric segment comparison
// and pre-release/SNAPSHOT qualifiers ordered before their corresponding release.
func compareMavenVersions(a, b string) int {
	if a == b {
		return 0
	}
	aBase, aQual, aHasQual := strings.Cut(a, "-")
	bBase, bQual, bHasQual := strings.Cut(b, "-")

	aParts := strings.Split(aBase, ".")
	bParts := strings.Split(bBase, ".")
	maxLen := len(aParts)
	if len(bParts) > maxLen {
		maxLen = len(bParts)
	}
	for i := 0; i < maxLen; i++ {
		ap := "0"
		if i < len(aParts) {
			ap = aParts[i]
		}
		bp := "0"
		if i < len(bParts) {
			bp = bParts[i]
		}
		if cmp := compareVersionToken(ap, bp); cmp != 0 {
			return cmp
		}
	}

	// Same base version: releases sort after qualified pre-releases/SNAPSHOTs.
	if aHasQual != bHasQual {
		if aHasQual {
			return -1
		}
		return 1
	}
	if aHasQual {
		if cmp := compareQualifiers(aQual, bQual); cmp != 0 {
			return cmp
		}
	}
	return strings.Compare(a, b)
}

func compareVersionToken(a, b string) int {
	ai, aErr := strconv.Atoi(a)
	bi, bErr := strconv.Atoi(b)
	if aErr == nil && bErr == nil {
		if ai < bi {
			return -1
		}
		if ai > bi {
			return 1
		}
		return 0
	}
	la, lb := strings.ToLower(a), strings.ToLower(b)
	if la != lb {
		return strings.Compare(la, lb)
	}
	return strings.Compare(a, b)
}

func compareQualifiers(a, b string) int {
	aTokens := splitQualifierTokens(a)
	bTokens := splitQualifierTokens(b)
	maxLen := len(aTokens)
	if len(bTokens) > maxLen {
		maxLen = len(bTokens)
	}
	for i := 0; i < maxLen; i++ {
		if i >= len(aTokens) {
			return -1
		}
		if i >= len(bTokens) {
			return 1
		}
		ra, rb := qualifierRank(aTokens[i]), qualifierRank(bTokens[i])
		if ra != rb {
			if ra < rb {
				return -1
			}
			return 1
		}
		if cmp := compareVersionToken(aTokens[i], bTokens[i]); cmp != 0 {
			return cmp
		}
	}
	return 0
}

func splitQualifierTokens(q string) []string {
	return strings.FieldsFunc(q, func(r rune) bool {
		return r == '.' || r == '-' || r == '_'
	})
}

func qualifierRank(tok string) int {
	switch strings.ToLower(tok) {
	case "alpha", "a":
		return 1
	case "beta", "b":
		return 2
	case "milestone", "m":
		return 3
	case "rc", "cr":
		return 4
	case "snapshot":
		return 5
	case "final", "ga", "release":
		return 6
	case "sp":
		return 7
	default:
		return 6
	}
}

func metadataChecksum(raw []byte, algo string) string {
	switch algo {
	case "sha512":
		sum := sha512.Sum512(raw)
		return hex.EncodeToString(sum[:])
	case "sha256":
		sum := sha256.Sum256(raw)
		return hex.EncodeToString(sum[:])
	case "sha1":
		sum := sha1.Sum(raw)
		return hex.EncodeToString(sum[:])
	case "md5":
		sum := md5.Sum(raw)
		return hex.EncodeToString(sum[:])
	default:
		return ""
	}
}

func serveMetadataBytes(w http.ResponseWriter, r *http.Request, xmlBytes []byte, checksumAlgo string) {
	if checksumAlgo != "" {
		body := []byte(metadataChecksum(xmlBytes, checksumAlgo))
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(body)
		}
		return
	}
	hex256 := metadataChecksum(xmlBytes, "sha256")
	hex1 := metadataChecksum(xmlBytes, "sha1")
	hexMD5 := metadataChecksum(xmlBytes, "md5")

	w.Header().Set("Content-Type", "application/xml")
	w.Header().Set("Content-Length", strconv.Itoa(len(xmlBytes)))
	w.Header().Set("ETag", fmt.Sprintf(`"%s"`, hex1))
	w.Header().Set("X-Checksum-Sha256", hex256)
	w.Header().Set("X-Checksum-Sha1", hex1)
	w.Header().Set("X-Checksum-Md5", hexMD5)
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(xmlBytes)
	}
}
