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

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

// Driver implements spi.FormatDriver for Apache Maven 2 repositories with 100% Nexus 3 URL & checksum compatibility.
type Driver struct{}

var _ spi.FormatDriver = (*Driver)(nil)

func New() *Driver { return &Driver{} }

func (d *Driver) Descriptor() spi.FormatDescriptor {
	return spi.FormatDescriptor{
		Name:        "maven",
		DisplayName: "Maven 2",
		Description: "Apache Maven 2 hosted, proxy, and group repositories with automatic sidecar checksums (.sha1/.md5/.sha256) and Nexus 3 /repository/{name}/ compatibility.",
		Capabilities: spi.FormatCapabilities{
			Hosted:          true,
			Proxy:           true,
			Group:           true,
			NexusPathCompat: true,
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
		w.WriteHeader(http.StatusCreated)
		return
	}

	ct := r.Header.Get("Content-Type")
	if ct == "" {
		ct = mavenContentType(cleanPath)
	}
	asset, err := rt.PutAsset(ctx, spi.PutAssetRequest{
		Repository:     repo,
		RelPath:        cleanPath,
		ContentType:    ct,
		Body:           r.Body,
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
	w.WriteHeader(http.StatusCreated)
}

func (d *Driver) serveRead(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, cleanPath string, coord *spi.Coordinate, rt spi.Runtime) {
	ctx := r.Context()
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

func (d *Driver) tryLocalOrSyntheticChecksum(w http.ResponseWriter, r *http.Request, repo domain.Repository, cleanPath string, rt spi.Runtime) bool {
	ctx := r.Context()
	if _, err := rt.HeadAsset(ctx, repo, cleanPath); err == nil {
		d.serveLocal(w, r, repo, cleanPath, rt)
		return true
	}
	// Synthesize .sha1 / .md5 / .sha256 on the fly from the verified primary asset (Nexus 3 standard behavior).
	if basePath, algo, ok := splitChecksumSuffix(cleanPath); ok {
		if primary, err := rt.HeadAsset(ctx, repo, basePath); err == nil {
			sum := checksumForAlgo(primary, algo)
			if sum != "" {
				body := []byte(sum)
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				w.Header().Set("Content-Length", strconv.Itoa(len(body)))
				w.WriteHeader(http.StatusOK)
				if r.Method != http.MethodHead {
					_, _ = w.Write(body)
				}
				return true
			}
		}
	}
	return false
}

func (d *Driver) serveLocal(w http.ResponseWriter, r *http.Request, repo domain.Repository, cleanPath string, rt spi.Runtime) {
	if r.Method == http.MethodHead {
		asset, err := rt.HeadAsset(r.Context(), repo, cleanPath)
		if err != nil {
			writeError(w, err)
			return
		}
		setHeaders(w, asset)
		w.WriteHeader(http.StatusOK)
		return
	}
	asset, rc, err := rt.GetAsset(r.Context(), repo, cleanPath)
	if err != nil {
		writeError(w, err)
		return
	}
	defer rc.Close()
	setHeaders(w, asset)
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, rc)
}

func (d *Driver) tryProxy(w http.ResponseWriter, r *http.Request, repo domain.Repository, cleanPath string, coord *spi.Coordinate, rt spi.Runtime) bool {
	if d.tryLocalOrSyntheticChecksum(w, r, repo, cleanPath, rt) {
		return true
	}
	ctx := r.Context()
	up, err := rt.FetchUpstream(ctx, repo, cleanPath)
	if err != nil {
		return false
	}
	defer up.Body.Close()
	if up.StatusCode != http.StatusOK {
		return false
	}
	ct := up.ContentType
	if ct == "" {
		ct = mavenContentType(cleanPath)
	}
	_, err = rt.PutAsset(ctx, spi.PutAssetRequest{
		Repository:   repo,
		RelPath:      cleanPath,
		ContentType:  ct,
		Body:         up.Body,
		Coordinate:   coord,
		UpstreamETag: up.ETag,
		IsProxyCache: true,
	})
	if err != nil {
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
	for _, suf := range []string{".sha256", ".sha1", ".md5"} {
		if strings.HasSuffix(p, suf) {
			return strings.TrimSuffix(p, suf), strings.TrimPrefix(suf, "."), true
		}
	}
	return "", "", false
}

func checksumForAlgo(asset domain.Asset, algo string) string {
	switch algo {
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

func setHeaders(w http.ResponseWriter, asset domain.Asset) {
	w.Header().Set("Content-Type", asset.ContentType)
	w.Header().Set("Content-Length", strconv.FormatInt(asset.SizeBytes, 10))
	w.Header().Set("ETag", fmt.Sprintf(`"%s"`, asset.SHA1))
	w.Header().Set("X-Checksum-Sha256", asset.SHA256)
	w.Header().Set("X-Checksum-Sha1", asset.SHA1)
	w.Header().Set("X-Checksum-Md5", asset.MD5)
}

func writeError(w http.ResponseWriter, err error) {
	if de, ok := domain.AsError(err); ok {
		if de.Status == http.StatusUnauthorized {
			w.Header().Set("WWW-Authenticate", `Basic realm="Arka"`)
		}
		http.Error(w, de.Message, de.Status)
		return
	}
	http.Error(w, "internal server error", http.StatusInternalServerError)
}
