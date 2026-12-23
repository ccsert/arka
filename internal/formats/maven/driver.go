package maven

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

// Driver implements spi.FormatDriver for Apache Maven 2 repositories with 100% Nexus 3 URL & checksum compatibility.
type Driver struct{}

var _ spi.FormatDriver = (*Driver)(nil)

func New() *Driver { return &Driver{} }

func (*Driver) AllowsOverwrite(key string) bool {
	_, _, metadata := splitMetadataRequest(key)
	return metadata || strings.HasSuffix(path.Base(path.Dir(key)), "-SNAPSHOT")
}

func (d *Driver) Descriptor() spi.FormatDescriptor {
	return spi.FormatDescriptor{
		Name:        "maven",
		DisplayName: "Maven 2",
		Description: "Apache Maven 2 hosted, proxy, and group repositories with automatic sidecar checksums (.sha1/.md5/.sha256) and Nexus 3 /repository/{name}/ compatibility.",
		Capabilities: spi.FormatCapabilities{
			Hosted:            true,
			RetentionRecovery: true,
			Proxy:             true,
			Group:             true,
			NexusPathCompat:   true, HostedDirectoryDelete: true,
		},
	}
}

func (d *Driver) ValidateConfig(_ json.RawMessage) error { return nil }

// ParsePath validates Maven 2 repository paths and extracts GAV coordinates for versioned artifact files.
// Examples:
//   - com/acme/demo/1.0.0/demo-1.0.0.jar       -> groupId=com.acme, artifactId=demo, version=1.0.0
//   - com/acme/demo/1.0.0-SNAPSHOT/demo-...pom -> groupId=com.acme, artifactId=demo, version=1.0.0-SNAPSHOT
//   - com/acme/demo/maven-metadata.xml         -> metadata asset (coord nil)
func (d *Driver) ParsePath(relPath string) (string, *spi.Coordinate, error) {
	trimmed := strings.TrimLeft(strings.TrimSpace(relPath), "/")
	if trimmed == "" {
		return "", nil, domain.InvalidInput("maven path cannot be empty")
	}
	if strings.Contains(trimmed, "\\") {
		return "", nil, domain.InvalidInput("invalid backslash in maven path")
	}
	segs := strings.Split(trimmed, "/")
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			return "", nil, domain.InvalidInput("invalid segment in maven path")
		}
	}
	cleanPath := path.Clean(trimmed)
	fileName := segs[len(segs)-1]

	// Sidecar checksums and maven-metadata.xml do not create standalone artifact records.
	if isChecksumFile(fileName) || strings.HasPrefix(fileName, "maven-metadata.xml") {
		return cleanPath, nil, nil
	}

	// Standard GAV layout requires at least 4 segments: <group...>/<artifactId>/<version>/<file>
	if len(segs) >= 4 {
		groupID := strings.Join(segs[:len(segs)-3], ".")
		artifactID := segs[len(segs)-3]
		version := segs[len(segs)-2]
		isSnapshot := strings.HasSuffix(version, "-SNAPSHOT")
		attrs, _ := json.Marshal(struct {
			GroupID    string `json:"groupId"`
			ArtifactID string `json:"artifactId"`
			Version    string `json:"version"`
			Snapshot   bool   `json:"snapshot"`
		}{
			GroupID:    groupID,
			ArtifactID: artifactID,
			Version:    version,
			Snapshot:   isSnapshot,
		})
		return cleanPath, &spi.Coordinate{
			Namespace:  groupID,
			Name:       artifactID,
			Version:    version,
			Attributes: attrs,
		}, nil
	}
	return cleanPath, nil, nil
}

func (d *Driver) ImportAsset(ctx context.Context, rt spi.Runtime, repo domain.Repository, relPath string, contentType string, body io.Reader, expectedSHA256 string) (domain.Asset, error) {
	cleanPath, coord, err := d.ParsePath(relPath)
	if err != nil {
		return domain.Asset{}, err
	}
	if contentType == "" {
		contentType = mavenContentType(cleanPath)
	}
	body, err = inspectPOM(cleanPath, body, coord)
	if err != nil {
		return domain.Asset{}, domain.InvalidInput("failed to read POM body")
	}
	return rt.PutAsset(ctx, spi.PutAssetRequest{
		Repository:     repo,
		RelPath:        cleanPath,
		ContentType:    contentType,
		Body:           body,
		Coordinate:     coord,
		ExpectedSHA256: expectedSHA256,
	})
}

func (d *Driver) Serve(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime) {
	cleanPath, coord, err := d.ParsePath(req.RelPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermRead); err != nil {
			writeError(w, err)
			return
		}
		d.serveRead(w, r, req, cleanPath, coord, rt)

	case http.MethodPut:
		if req.Repository.Type != domain.RepoTypeHosted {
			http.Error(w, "maven deploy requires a hosted repository", http.StatusMethodNotAllowed)
			return
		}
		if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermWrite); err != nil {
			writeError(w, err)
			return
		}
		d.serveUpload(w, r, req.Repository, cleanPath, coord, rt)

	case http.MethodDelete:
		if req.Repository.Type != domain.RepoTypeHosted {
			http.Error(w, "delete requires a hosted repository", http.StatusMethodNotAllowed)
			return
		}
		if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermWrite); err != nil {
			writeError(w, err)
			return
		}
		if err := rt.DeleteAsset(r.Context(), req.Repository, cleanPath); err != nil {
			writeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)

	default:
		w.Header().Set("Allow", "GET, HEAD, PUT, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (d *Driver) serveUpload(w http.ResponseWriter, r *http.Request, repo domain.Repository, cleanPath string, coord *spi.Coordinate, rt spi.Runtime) {
	ctx := r.Context()

	// If uploading a sidecar checksum (.sha1 / .md5 / .sha256), verify it matches the primary artifact if already uploaded.
	if basePath, algo, ok := splitChecksumSuffix(cleanPath); ok {
		rawBytes, err := io.ReadAll(io.LimitReader(r.Body, 4096))
		if err != nil {
			http.Error(w, "failed to read checksum body", http.StatusBadRequest)
			return
		}
		uploadedSum := extractHexDigest(string(rawBytes))
		if primary, err := rt.HeadAsset(ctx, repo, basePath); err == nil {
			expected := checksumForAlgo(primary, algo)
			if expected != "" && uploadedSum != "" && !strings.EqualFold(expected, uploadedSum) {
				writeError(w, domain.ChecksumMismatch(fmt.Sprintf("%s checksum mismatch for %s", algo, basePath)))
				return
			}
		}
		asset, err := rt.PutAsset(ctx, spi.PutAssetRequest{
			Repository:  repo,
			RelPath:     cleanPath,
			ContentType: "text/plain; charset=utf-8",
			Body:        bytes.NewReader(rawBytes),
		})
		if err != nil {
			writeError(w, err)
			return
		}
		setHeaders(w, asset)
		w.Header().Set("Content-Length", "0")
		w.WriteHeader(http.StatusCreated)
		return
	}

	ct := r.Header.Get("Content-Type")
	if ct == "" {
		ct = mavenContentType(cleanPath)
	}
	body, err := inspectPOM(cleanPath, r.Body, coord)
	if err != nil {
		writeError(w, domain.InvalidInput("failed to read POM body"))
		return
	}
	asset, err := rt.PutAsset(ctx, spi.PutAssetRequest{
		Repository:     repo,
		RelPath:        cleanPath,
		ContentType:    ct,
		Body:           body,
		Coordinate:     coord,
		ExpectedSHA256: strings.TrimSpace(r.Header.Get("X-Checksum-Sha256")),
		ExpectedSHA1:   strings.TrimSpace(r.Header.Get("X-Checksum-Sha1")),
		ExpectedMD5:    strings.TrimSpace(r.Header.Get("X-Checksum-Md5")),
	})
	if err != nil {
		writeError(w, err)
		return
	}
	setHeaders(w, asset)
	w.Header().Set("Content-Length", "0")
	w.WriteHeader(http.StatusCreated)
}

func (d *Driver) serveRead(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, cleanPath string, coord *spi.Coordinate, rt spi.Runtime) {
	ctx := r.Context()
	if metaPath, checksumAlgo, isMeta := splitMetadataRequest(cleanPath); isMeta {
		if err := d.serveMetadata(w, r, req, metaPath, checksumAlgo, rt); err != nil {
			writeError(w, err)
		}
		return
	}
	switch req.Repository.Type {
	case domain.RepoTypeHosted:
		if !d.tryLocalOrSyntheticChecksum(w, r, req.Repository, cleanPath, rt) {
			http.Error(w, "maven artifact not found", http.StatusNotFound)
		}
	case domain.RepoTypeProxy:
		if !d.tryProxy(w, r, req.Repository, cleanPath, coord, rt) {
			http.Error(w, "maven artifact not found", http.StatusNotFound)
		}
	case domain.RepoTypeGroup:
		members, err := rt.ResolveGroupMembers(ctx, req.Repository, req.Principal)
		if err != nil {
			writeError(w, err)
			return
		}
		for _, m := range members {
			if m.Type == domain.RepoTypeHosted && d.tryLocalOrSyntheticChecksum(w, r, m, cleanPath, rt) {
				return
			}
			if m.Type == domain.RepoTypeProxy && d.tryProxy(w, r, m, cleanPath, coord, rt) {
				return
			}
		}
		http.Error(w, "maven artifact not found", http.StatusNotFound)
	}
}

func (d *Driver) serveMetadata(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, metaPath, checksumAlgo string, rt spi.Runtime) error {
	ctx := r.Context()
	var xmlBytes []byte
	var err error
	switch req.Repository.Type {
	case domain.RepoTypeHosted:
		xmlBytes, _, err = d.resolveHostedMetadata(ctx, req.Repository, metaPath, rt)
	case domain.RepoTypeProxy:
		xmlBytes, _, err = d.resolveProxyMetadata(ctx, req.Repository, metaPath, rt)
	case domain.RepoTypeGroup:
		xmlBytes, err = d.resolveGroupMetadata(ctx, req.Repository, req.Principal, metaPath, rt)
	default:
		return domain.NotFound("maven metadata not found")
	}
	if err != nil {
		return err
	}
	if len(xmlBytes) == 0 {
		return domain.NotFound("maven metadata not found")
	}

	serveMetadataBytes(w, r, xmlBytes, checksumAlgo)
	return nil
}

func (d *Driver) resolveHostedMetadata(ctx context.Context, repo domain.Repository, metaPath string, rt spi.Runtime) ([]byte, *MavenMetadata, error) {
	groupID, artifactID, prefix, hasGAV := parseMetadataGAV(metaPath)
	allowed, err := hostedMetadataAccess(ctx, rt, repo)
	if err != nil {
		return nil, nil, err
	}
	var explicitBytes []byte
	var explicitMeta *MavenMetadata
	// Stored metadata can describe the entire repository, including data
	// generated by reindex. Restricted reads only use visible asset rows.
	if allowed == nil {
		_, rc, err := rt.GetAsset(ctx, repo, metaPath)
		switch {
		case err == nil:
			explicitBytes, err = io.ReadAll(rc)
			_ = rc.Close()
			if err != nil {
				return nil, nil, err
			}
			explicitMeta, _ = ParseMavenMetadata(explicitBytes)
		case !domain.IsCode(err, domain.ErrCodeNotFound):
			return nil, nil, err
		}
	}

	var generated *MavenMetadata
	if hasGAV {
		inventory := newMetadataInventory(groupID, artifactID)
		snapshots := newSnapshotMetadataInventory(metaPath)
		err := walkVisibleAssets(ctx, rt, repo, prefix, allowed, func(a domain.Asset) error {
			if snapshots == nil || inventory.matchesArtifactLayout(artifactID, a.Path) {
				inventory.add(a)
			}
			if snapshots != nil && len(explicitBytes) == 0 {
				snapshots.add(a)
			}
			return nil
		})
		if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
			return nil, nil, err
		}
		// Timestamped artifacts directly inside the requested directory identify
		// version-level metadata. Child directories are artifact-level evidence.
		if snapshots != nil && len(snapshots.parts) > 0 {
			meta := snapshots.metadata()
			raw, err := MarshalMavenMetadata(meta)
			return raw, meta, err
		}
		if snapshots != nil && explicitMeta != nil && explicitMeta.Version == path.Base(snapshots.dir) {
			return explicitBytes, explicitMeta, nil
		}
		if len(inventory.versions) > 0 {
			generated = inventory.metadata(groupID, artifactID)
		}
	}

	switch {
	case explicitMeta != nil && (generated != nil || len(explicitMeta.Versioning.Versions) > 0):
		merged := MergeMavenMetadata(explicitMeta, generated)
		if merged.GroupID == "" {
			merged.GroupID = groupID
		}
		if merged.ArtifactID == "" {
			merged.ArtifactID = artifactID
		}
		xmlBytes, err := MarshalMavenMetadata(merged)
		return xmlBytes, merged, err
	case generated != nil:
		xmlBytes, err := MarshalMavenMetadata(generated)
		return xmlBytes, generated, err
	case len(explicitBytes) > 0:
		return explicitBytes, explicitMeta, nil
	default:
		return nil, nil, domain.NotFound("maven metadata not found")
	}
}

func (d *Driver) resolveProxyMetadata(ctx context.Context, repo domain.Repository, metaPath string, rt spi.Runtime) ([]byte, *MavenMetadata, error) {
	raw, err := spi.ReadProxyAsset(ctx, rt, repo, metaPath, spi.ProxyCacheOptions{
		Mutable: true, ContentType: "application/xml", MaxBytes: 16 << 20,
	})
	if err != nil {
		return nil, nil, err
	}
	parsed, _ := ParseMavenMetadata(raw)
	return filteredMetadata(ctx, rt, repo, metaPath, raw, parsed, core.ReleaseWindow(rt, repo))
}

func (d *Driver) resolveGroupMetadata(ctx context.Context, group domain.Repository, principal domain.Principal, metaPath string, rt spi.Runtime) ([]byte, error) {
	members, err := rt.ResolveGroupMembers(ctx, group, principal)
	if err != nil {
		return nil, err
	}
	groupID, artifactID, _, _ := parseMetadataGAV(metaPath)

	snapshots := newSnapshotMetadataInventory(metaPath)
	var snapshotFallback []byte
	var docs []*MavenMetadata
	var fallbackRaw []byte

	for _, m := range members {
		var raw []byte
		var meta *MavenMetadata
		switch m.Type {
		case domain.RepoTypeHosted:
			raw, meta, err = d.resolveHostedMetadata(ctx, m, metaPath, rt)
		case domain.RepoTypeProxy:
			raw, meta, err = d.resolveProxyMetadata(ctx, m, metaPath, rt)
		default:
			continue
		}
		if domain.IsCode(err, domain.ErrCodeNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if snapshots != nil {
			snapshots.merge(meta)
			if meta != nil && meta.Version == path.Base(snapshots.dir) {
				if snapshotFallback == nil {
					snapshotFallback = raw
				}
				continue
			}
		}
		if fallbackRaw == nil && len(raw) > 0 {
			fallbackRaw = raw
		}
		if meta != nil && (len(meta.Versioning.Versions) > 0 || meta.Versioning.Latest != "" || meta.Versioning.Release != "") {
			docs = append(docs, meta)
		}
	}

	if snapshots != nil && len(snapshots.parts) > 0 {
		return MarshalMavenMetadata(snapshots.metadata())
	}
	if len(snapshotFallback) > 0 {
		return snapshotFallback, nil
	}

	if len(docs) > 0 {
		merged := MergeMavenMetadata(docs...)
		if merged.GroupID == "" {
			merged.GroupID = groupID
		}
		if merged.ArtifactID == "" {
			merged.ArtifactID = artifactID
		}
		xmlBytes, err := MarshalMavenMetadata(merged)
		if err != nil {
			return nil, err
		}
		return xmlBytes, nil
	}

	if len(fallbackRaw) > 0 {
		return fallbackRaw, nil
	}

	return nil, domain.NotFound("maven metadata not found")
}

func (d *Driver) tryLocalOrSyntheticChecksum(w http.ResponseWriter, r *http.Request, repo domain.Repository, cleanPath string, rt spi.Runtime) bool {
	ctx := r.Context()
	if _, err := rt.HeadAsset(ctx, repo, cleanPath); err == nil {
		d.serveLocal(w, r, repo, cleanPath, rt)
		return true
	}
	// Synthesize .sha1 / .md5 / .sha256 on the fly from the verified primary asset (Nexus 3 standard behavior).
	if basePath, algo, ok := splitChecksumSuffix(cleanPath); ok {
		if primary, err := rt.HeadAsset(ctx, repo, basePath); err == nil {
			return serveSyntheticChecksum(w, r, primary, algo)
		}
	}
	return false
}

func serveSyntheticChecksum(w http.ResponseWriter, r *http.Request, asset domain.Asset, algo string) bool {
	sum := checksumForAlgo(asset, algo)
	if sum == "" {
		return false
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(sum)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = io.WriteString(w, sum)
	}
	return true
}

func (d *Driver) serveLocal(w http.ResponseWriter, r *http.Request, repo domain.Repository, cleanPath string, rt spi.Runtime) {
	if err := spi.ServeAsset(w, r, rt, repo, cleanPath, spi.ServeAssetOptions{
		AllowPresignRedirect: !isChecksumFile(cleanPath),
		AssetHeaders: func(headers http.Header, asset domain.Asset) {
			if asset.SHA1 != "" {
				headers.Set("ETag", fmt.Sprintf(`"%s"`, asset.SHA1))
			}
		},
	}); err != nil {
		writeError(w, err)
	}
}

func (d *Driver) tryProxy(w http.ResponseWriter, r *http.Request, repo domain.Repository, cleanPath string, coord *spi.Coordinate, rt spi.Runtime) bool {
	ctx := r.Context()
	if age := core.ReleaseWindow(rt, repo); age.Minutes != 0 {
		dir := path.Dir(cleanPath)
		if err := checkRelease(ctx, rt, repo, path.Dir(dir), path.Base(dir), cleanPath, age); err != nil {
			core.NoStore(w)
			writeError(w, err)
			return true
		}
	}
	if basePath, algo, ok := splitChecksumSuffix(cleanPath); ok {
		if _, sidecarErr := rt.HeadAsset(ctx, repo, cleanPath); domain.IsCode(sidecarErr, domain.ErrCodeNotFound) {
			if _, primaryErr := rt.HeadAsset(ctx, repo, basePath); primaryErr == nil {
				_, baseCoord, _ := d.ParsePath(basePath)
				asset, found, err := spi.ResolveProxyAsset(ctx, rt, repo, basePath, spi.ProxyCacheOptions{
					Mutable:     strings.HasSuffix(path.Base(path.Dir(basePath)), "-SNAPSHOT"),
					Coordinate:  baseCoord,
					ContentType: mavenContentType(basePath),
				})
				if err == nil && found && serveSyntheticChecksum(w, r, asset, algo) {
					return true
				}
			}
		}
	}
	_, found, err := spi.ResolveProxyAsset(r.Context(), rt, repo, cleanPath, spi.ProxyCacheOptions{
		Coordinate:  coord,
		ContentType: mavenContentType(cleanPath),
		Mutable:     strings.HasSuffix(path.Base(path.Dir(cleanPath)), "-SNAPSHOT"),
	})
	if err != nil {
		writeError(w, err)
		return true
	}
	if !found {
		return false
	}
	d.serveLocal(w, r, repo, cleanPath, rt)
	return true
}

func (d *Driver) ClientSnippets(baseURL string, repo domain.Repository) []spi.ClientSnippet {
	endpoint := fmt.Sprintf("%s/repository/%s/", strings.TrimRight(baseURL, "/"), repo.Name)
	snippets := []spi.ClientSnippet{
		{
			Title:       "Maven settings.xml (Drop-in Nexus Replacement)",
			Language:    "xml",
			Description: "Use your existing Maven server credentials or an Arka API token as <password>.",
			Content: fmt.Sprintf(`<settings>
  <servers>
    <server>
      <id>%s</id>
      <username>YOUR_USERNAME</username>
      <password>YOUR_ARKA_API_TOKEN</password>
    </server>
  </servers>
  <mirrors>
    <mirror>
      <id>%s</id>
      <mirrorOf>*</mirrorOf>
      <url>%s</url>
    </mirror>
  </mirrors>
</settings>`, repo.Name, repo.Name, endpoint),
		},
	}
	if repo.Type == domain.RepoTypeHosted {
		snippets = append(snippets, spi.ClientSnippet{
			Title:       "pom.xml distributionManagement",
			Language:    "xml",
			Description: "Deploy Maven releases or SNAPSHOTs directly with mvn deploy.",
			Content: fmt.Sprintf(`<distributionManagement>
  <repository>
    <id>%s</id>
    <url>%s</url>
  </repository>
</distributionManagement>`, repo.Name, endpoint),
		})
	}
	return snippets
}

func isChecksumFile(name string) bool {
	return strings.HasSuffix(name, ".sha1") ||
		strings.HasSuffix(name, ".md5") ||
		strings.HasSuffix(name, ".sha256") ||
		strings.HasSuffix(name, ".sha512")
}

func splitChecksumSuffix(p string) (basePath, algo string, ok bool) {
	for _, suf := range []string{".sha512", ".sha256", ".sha1", ".md5"} {
		if strings.HasSuffix(p, suf) {
			return strings.TrimSuffix(p, suf), strings.TrimPrefix(suf, "."), true
		}
	}
	return "", "", false
}

func checksumForAlgo(asset domain.Asset, algo string) string {
	switch algo {
	case "sha512":
		return asset.SHA512
	case "sha256":
		return asset.SHA256
	case "sha1":
		return asset.SHA1
	case "md5":
		return asset.MD5
	default:
		return ""
	}
}

func extractHexDigest(raw string) string {
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) == 0 {
		return ""
	}
	return strings.ToLower(fields[0])
}

func mavenContentType(p string) string {
	switch {
	case strings.HasSuffix(p, ".xml"), strings.HasSuffix(p, ".pom"):
		return "application/xml"
	case strings.HasSuffix(p, ".jar"), strings.HasSuffix(p, ".war"), strings.HasSuffix(p, ".ear"):
		return "application/java-archive"
	case strings.HasSuffix(p, ".sha1"), strings.HasSuffix(p, ".md5"), strings.HasSuffix(p, ".sha256"), strings.HasSuffix(p, ".asc"):
		return "text/plain; charset=utf-8"
	default:
		return "application/octet-stream"
	}
}

func writeError(w http.ResponseWriter, err error) {
	if domain.IsCode(err, domain.ErrCodeQuarantined) {
		core.NoStore(w)
	}
	if spi.WritePolicyProblem(w, err) {
		return
	}
	if de, ok := domain.AsError(err); ok {
		if de.Status == http.StatusUnauthorized {
			w.Header().Set("WWW-Authenticate", `Basic realm="Arka"`)
		}
		http.Error(w, de.Message, de.Status)
		return
	}
	http.Error(w, "internal server error", http.StatusInternalServerError)
}

func setHeaders(w http.ResponseWriter, asset domain.Asset) {
	w.Header().Set("Content-Type", asset.ContentType)
	w.Header().Set("Content-Length", strconv.FormatInt(asset.SizeBytes, 10))
	w.Header().Set("ETag", fmt.Sprintf(`"%s"`, asset.SHA1))
	w.Header().Set("X-Checksum-Sha256", asset.SHA256)
	w.Header().Set("X-Checksum-Sha1", asset.SHA1)
	w.Header().Set("X-Checksum-Md5", asset.MD5)
}

func (*Driver) Presentation() spi.CatalogPresentation {
	return spi.CatalogPresentation{Classify: func(p string) spi.AssetRole {
		if isChecksumFile(p) || strings.HasSuffix(p, ".asc") || strings.HasSuffix(p, ".sig") {
			return spi.Evidence
		}
		if strings.HasSuffix(p, "maven-metadata.xml") {
			return spi.Index
		}
		if strings.HasSuffix(p, ".pom") || strings.HasSuffix(p, "-sources.jar") || strings.HasSuffix(p, "-javadoc.jar") {
			return spi.Variant
		}
		return spi.Primary
	}, Compare: compareMavenVersions}
}

// Metadata is merged by the protocol and checksums can be synthesized by a
// higher-priority member even when only a lower-priority sidecar is stored.
func (d *Driver) GroupFile(p string) bool {
	if _, _, meta := splitMetadataRequest(p); meta || isChecksumFile(p) {
		return false
	}
	clean, _, err := d.ParsePath(p)
	return err == nil && clean == p
}
