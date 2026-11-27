package oci

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

var (
	sha256HexRe = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
	imageNameRe = regexp.MustCompile(`^[a-z0-9]+([._-][a-z0-9]+)*(/[a-z0-9]+([._-][a-z0-9]+)*)*$`)
	tagNameRe   = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,127}$`)
)

// Driver is stateless. Upload state lives in PostgreSQL and the repository pool.
type Driver struct{}

var _ spi.FormatDriver = (*Driver)(nil)

func New() *Driver { return &Driver{} }

func (*Driver) AllowsOverwrite(key string) bool { return strings.HasPrefix(key, "manifests/tags/") }

func (d *Driver) Descriptor() spi.FormatDescriptor {
	return spi.FormatDescriptor{
		Name:        "oci",
		DisplayName: "OCI / Docker",
		Description: "OCI Distribution Spec v1.1 / Docker Registry v2 for container images and OCI artifacts with chunked & monolithic blob uploads, manifests, tags, Hosted/Proxy/Group, and Nexus 3 compatibility.",
		Capabilities: spi.FormatCapabilities{
			Hosted:          true,
			Proxy:           true,
			Group:           true,
			NexusPathCompat: true,
		},
	}
}

func (d *Driver) ValidateConfig(_ json.RawMessage) error { return nil }

// ParsePath validates stored OCI asset paths (blobs/{sha256}, manifests/digests/{name}/sha256:{hex}, manifests/tags/{name}/{tag}).
func (d *Driver) ParsePath(relPath string) (string, *spi.Coordinate, error) {
	trimmed := strings.Trim(strings.TrimSpace(relPath), "/")
	if trimmed == "" {
		return "", nil, domain.InvalidInput("oci path cannot be empty")
	}
	if strings.Contains(trimmed, "\\") {
		return "", nil, domain.InvalidInput("invalid backslash in oci path")
	}
	segs := strings.Split(trimmed, "/")
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			return "", nil, domain.InvalidInput("invalid segment in oci path")
		}
	}
	cleanPath := path.Clean(trimmed)

	// manifests/tags/{imageName...}/{tag}
	if len(segs) >= 4 && segs[0] == "manifests" && segs[1] == "tags" {
		imageName := strings.Join(segs[2:len(segs)-1], "/")
		tag := segs[len(segs)-1]
		return cleanPath, buildCoord(imageName, tag), nil
	}

	return cleanPath, nil, nil
}

// Serve handles Nexus-compatible /repository/{repo}/v2/... requests.
func (d *Driver) Serve(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime) {
	w.Header().Set("Docker-Distribution-Api-Version", "registry/2.0")

	trimmed := strings.TrimLeft(strings.TrimSpace(req.RelPath), "/")
	if trimmed != "v2" && !strings.HasPrefix(trimmed, "v2/") {
		writeOCIError(w, http.StatusNotFound, "UNSUPPORTED", "OCI endpoints must be accessed under /v2/")
		return
	}
	restPath := strings.TrimPrefix(strings.TrimPrefix(trimmed, "v2"), "/")
	v2Prefix := joinPrefix(req.BaseURL, fmt.Sprintf("/repository/%s/v2", req.Repository.Name))
	d.serveV2Internal(w, r, req.Repository, restPath, req.Principal, req.BaseURL, v2Prefix, rt)
}

// ServeV2 handles standard Docker Registry /v2/{repo}/{restPath...} requests mounted by the protocol router.
func (d *Driver) ServeV2(w http.ResponseWriter, r *http.Request, repo domain.Repository, restPath string, principal domain.Principal, baseURL string, rt spi.Runtime) {
	w.Header().Set("Docker-Distribution-Api-Version", "registry/2.0")
	v2Prefix := joinPrefix(baseURL, fmt.Sprintf("/v2/%s", repo.Name))
	d.serveV2Internal(w, r, repo, strings.TrimLeft(strings.TrimSpace(restPath), "/"), principal, baseURL, v2Prefix, rt)
}

type ociRouteKind int

const (
	routeUnknown ociRouteKind = iota
	routeVersionCheck
	routeBlobUploadsStart
	routeBlobUploadsSession
	routeBlobs
	routeManifests
	routeTagsList
)

type ociRoute struct {
	kind      ociRouteKind
	imageName string
	ref       string
}

func parseV2Route(restPath string) (ociRoute, error) {
	clean := strings.Trim(restPath, "/")
	if clean == "" {
		return ociRoute{kind: routeVersionCheck}, nil
	}
	if strings.Contains(clean, "\\") {
		return ociRoute{}, domain.InvalidInput("invalid backslash in oci path")
	}
	for _, seg := range strings.Split(clean, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return ociRoute{}, domain.InvalidInput("invalid path segment in oci path")
		}
	}

	// .../blobs/uploads (POST start or monolithic)
	if strings.HasSuffix(clean, "/blobs/uploads") {
		img := strings.TrimSuffix(clean, "/blobs/uploads")
		if !isValidImageName(img) {
			return ociRoute{}, domain.InvalidInput("invalid oci image name")
		}
		return ociRoute{kind: routeBlobUploadsStart, imageName: img}, nil
	}

	// .../blobs/uploads/{uuid}
	if idx := strings.LastIndex(clean, "/blobs/uploads/"); idx > 0 {
		img := clean[:idx]
		uid := clean[idx+len("/blobs/uploads/"):]
		if !isValidImageName(img) || uid == "" || strings.Contains(uid, "/") {
			return ociRoute{}, domain.InvalidInput("invalid blob upload session path")
		}
		return ociRoute{kind: routeBlobUploadsSession, imageName: img, ref: uid}, nil
	}

	// .../blobs/{digest}
	if idx := strings.LastIndex(clean, "/blobs/"); idx > 0 {
		img := clean[:idx]
		digest := clean[idx+len("/blobs/"):]
		if !isValidImageName(img) || digest == "" || strings.Contains(digest, "/") {
			return ociRoute{}, domain.InvalidInput("invalid blob path")
		}
		return ociRoute{kind: routeBlobs, imageName: img, ref: digest}, nil
	}

	// .../manifests/{reference}
	if idx := strings.LastIndex(clean, "/manifests/"); idx > 0 {
		img := clean[:idx]
		ref := clean[idx+len("/manifests/"):]
		if !isValidImageName(img) || ref == "" || strings.Contains(ref, "/") {
			return ociRoute{}, domain.InvalidInput("invalid manifest path")
		}
		return ociRoute{kind: routeManifests, imageName: img, ref: ref}, nil
	}

	// .../tags/list
	if strings.HasSuffix(clean, "/tags/list") {
		img := strings.TrimSuffix(clean, "/tags/list")
		if !isValidImageName(img) {
			return ociRoute{}, domain.InvalidInput("invalid image name for tags list")
		}
		return ociRoute{kind: routeTagsList, imageName: img}, nil
	}

	return ociRoute{kind: routeUnknown}, nil
}

func (d *Driver) serveV2Internal(w http.ResponseWriter, r *http.Request, repo domain.Repository, restPath string, principal domain.Principal, baseURL, v2Prefix string, rt spi.Runtime) {
	route, err := parseV2Route(restPath)
	if err != nil {
		writeOCIError(w, http.StatusBadRequest, "NAME_INVALID", err.Error())
		return
	}

	pullScope := buildRepositoryScope(repo.Name, route.imageName, "pull")
	pushScope := buildRepositoryScope(repo.Name, route.imageName, "push")

	switch route.kind {
	case routeVersionCheck:
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			writeOCIError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "method not allowed")
			return
		}
		if err := rt.Authorize(r.Context(), principal, repo, domain.PermRead); err != nil {
			writeDomainOCIErrorWithChallenge(w, err, baseURL, "")
			return
		}
		body := []byte("{}")
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(body)
		}

	case routeBlobUploadsStart:
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			writeOCIError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "method not allowed")
			return
		}
		if repo.Type != domain.RepoTypeHosted {
			writeOCIError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "blob upload requires a hosted repository")
			return
		}
		if err := rt.Authorize(r.Context(), principal, repo, domain.PermWrite); err != nil {
			writeDomainOCIErrorWithChallenge(w, err, baseURL, pushScope)
			return
		}
		d.handleBlobUploadStart(w, r, repo, route.imageName, v2Prefix, rt)

	case routeBlobUploadsSession:
		if repo.Type != domain.RepoTypeHosted {
			writeOCIError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "blob upload requires a hosted repository")
			return
		}
		if err := rt.Authorize(r.Context(), principal, repo, domain.PermWrite); err != nil {
			writeDomainOCIErrorWithChallenge(w, err, baseURL, pushScope)
			return
		}
		d.handleUploadSession(w, r, repo, route, v2Prefix, rt)

	case routeBlobs:
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			if err := rt.Authorize(r.Context(), principal, repo, domain.PermRead); err != nil {
				writeDomainOCIErrorWithChallenge(w, err, baseURL, pullScope)
				return
			}
			d.handleBlobRead(w, r, repo, principal, route.imageName, route.ref, rt)
		case http.MethodDelete:
			if repo.Type != domain.RepoTypeHosted {
				writeOCIError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "blob delete requires a hosted repository")
				return
			}
			if err := rt.Authorize(r.Context(), principal, repo, domain.PermWrite); err != nil {
				writeDomainOCIErrorWithChallenge(w, err, baseURL, pushScope)
				return
			}
			hexDigest, ok := parseSHA256Digest(route.ref)
			if !ok {
				writeOCIError(w, http.StatusBadRequest, "DIGEST_INVALID", "invalid sha256 digest")
				return
			}
			if err := rt.DeleteAsset(r.Context(), repo, "blobs/"+hexDigest); err != nil {
				writeDomainOCIErrorWithChallenge(w, err, baseURL, pushScope)
				return
			}
			w.WriteHeader(http.StatusAccepted)
		default:
			w.Header().Set("Allow", "GET, HEAD, DELETE")
			writeOCIError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "method not allowed")
		}

	case routeManifests:
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			if err := rt.Authorize(r.Context(), principal, repo, domain.PermRead); err != nil {
				writeDomainOCIErrorWithChallenge(w, err, baseURL, pullScope)
				return
			}
			d.handleManifestRead(w, r, repo, principal, route.imageName, route.ref, rt)
		case http.MethodPut:
			if repo.Type != domain.RepoTypeHosted {
				writeOCIError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "manifest push requires a hosted repository")
				return
			}
			if err := rt.Authorize(r.Context(), principal, repo, domain.PermWrite); err != nil {
				writeDomainOCIErrorWithChallenge(w, err, baseURL, pushScope)
				return
			}
			d.handleManifestPut(w, r, repo, route.imageName, route.ref, v2Prefix, rt)
		case http.MethodDelete:
			if repo.Type != domain.RepoTypeHosted {
				writeOCIError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "manifest delete requires a hosted repository")
				return
			}
			if err := rt.Authorize(r.Context(), principal, repo, domain.PermWrite); err != nil {
				writeDomainOCIErrorWithChallenge(w, err, baseURL, pushScope)
				return
			}
			assetPath, ok := manifestAssetPath(route.imageName, route.ref)
			if !ok {
				writeOCIError(w, http.StatusBadRequest, "MANIFEST_INVALID", "invalid manifest reference")
				return
			}
			if err := rt.DeleteAsset(r.Context(), repo, assetPath); err != nil {
				writeDomainOCIErrorWithChallenge(w, err, baseURL, pushScope)
				return
			}
			w.WriteHeader(http.StatusAccepted)
		default:
			w.Header().Set("Allow", "GET, HEAD, PUT, DELETE")
			writeOCIError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "method not allowed")
		}

	case routeTagsList:
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			writeOCIError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "method not allowed")
			return
		}
		if err := rt.Authorize(r.Context(), principal, repo, domain.PermRead); err != nil {
			writeDomainOCIErrorWithChallenge(w, err, baseURL, pullScope)
			return
		}
		d.handleTagsList(w, r, repo, principal, route.imageName, rt)

	default:
		writeOCIError(w, http.StatusNotFound, "UNSUPPORTED", "unknown OCI v2 endpoint")
	}
}

func (d *Driver) ClientSnippets(baseURL string, repo domain.Repository) []spi.ClientSnippet {
	host := extractRegistryHost(baseURL)
	imageRef := fmt.Sprintf("%s/%s/my-app:1.0.0", host, repo.Name)

	snippets := []spi.ClientSnippet{
		{
			Title:       "Docker Login & Pull",
			Language:    "bash",
			Description: "Authenticate Docker or Podman against Arka and pull container images.",
			Content: fmt.Sprintf(`docker login %s -u YOUR_USERNAME -p YOUR_ARKA_API_TOKEN
docker pull %s`, host, imageRef),
		},
	}
	if repo.Type == "" || repo.Type == domain.RepoTypeHosted {
		snippets = append(snippets, spi.ClientSnippet{
			Title:       "Docker Tag & Push",
			Language:    "bash",
			Description: "Tag a local image and push it to this hosted OCI repository.",
			Content: fmt.Sprintf(`docker tag my-app:1.0.0 %s
docker push %s`, imageRef, imageRef),
		})
	}
	return snippets
}

// --- Helpers ---

func isValidImageName(name string) bool {
	return name != "" && imageNameRe.MatchString(name)
}

func parseSHA256Digest(raw string) (string, bool) {
	if !strings.HasPrefix(raw, "sha256:") {
		return "", false
	}
	hexPart := strings.TrimPrefix(raw, "sha256:")
	if !sha256HexRe.MatchString(hexPart) {
		return "", false
	}
	return strings.ToLower(hexPart), true
}

func manifestAssetPath(imageName, ref string) (string, bool) {
	if hexDigest, ok := parseSHA256Digest(ref); ok {
		return "manifests/sha256/" + hexDigest, true
	}
	if tagNameRe.MatchString(ref) {
		return fmt.Sprintf("manifests/tags/%s/%s", imageName, ref), true
	}
	return "", false
}

func buildCoord(imageName, reference string) *spi.Coordinate {
	attrs, _ := json.Marshal(struct {
		Image     string `json:"image"`
		Reference string `json:"reference"`
	}{
		Image:     imageName,
		Reference: reference,
	})
	return &spi.Coordinate{
		Namespace:  imageName,
		Name:       imageName,
		Version:    reference,
		Attributes: attrs,
	}
}

func joinPrefix(baseURL, suffix string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if trimmed == "" {
		return suffix
	}
	return trimmed + suffix
}

func extractRegistryHost(baseURL string) string {
	trimmed := strings.TrimSpace(baseURL)
	if u, err := url.Parse(trimmed); err == nil && u.Host != "" {
		return u.Host
	}
	trimmed = strings.TrimPrefix(strings.TrimPrefix(trimmed, "https://"), "http://")
	trimmed = strings.TrimRight(trimmed, "/")
	if trimmed == "" {
		return "localhost:8080"
	}
	return trimmed
}

func writeOCIError(w http.ResponseWriter, status int, code, message string) {
	body, _ := json.Marshal(struct {
		Errors []struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"errors"`
	}{
		Errors: []struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}{{Code: code, Message: message}},
	})
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func writeDomainOCIError(w http.ResponseWriter, err error) {
	writeDomainOCIErrorWithChallenge(w, err, "", "")
}

func writeDomainOCIErrorWithChallenge(w http.ResponseWriter, err error, baseURL, scope string) {
	if spi.WritePolicyProblem(w, err) {
		return
	}
	if de, ok := domain.AsError(err); ok {
		code := "UNKNOWN"
		switch de.Code {
		case domain.ErrCodeUnauthorized:
			code = "UNAUTHORIZED"
			w.Header().Set("WWW-Authenticate", BuildBearerChallenge(baseURL, scope))
		case domain.ErrCodeForbidden, domain.ErrCodeQuarantined:
			code = "DENIED"
		case domain.ErrCodeNotFound:
			code = "NAME_UNKNOWN"
		case domain.ErrCodeChecksumMismatch:
			code = "DIGEST_INVALID"
		case domain.ErrCodeInvalidInput:
			code = "NAME_INVALID"
		}
		writeOCIError(w, de.Status, code, de.Message)
		return
	}
	writeOCIError(w, http.StatusInternalServerError, "UNKNOWN", "internal server error")
}
