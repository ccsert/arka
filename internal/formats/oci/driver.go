package oci

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

var (
	sha256HexRe = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
	imageNameRe = regexp.MustCompile(`^[a-z0-9]+([._-][a-z0-9]+)*(/[a-z0-9]+([._-][a-z0-9]+)*)*$`)
	tagNameRe   = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,127}$`)
)

type uploadSession struct {
	mu        sync.Mutex
	id        string
	repoID    domain.RepoID
	imageName string
	filePath  string
	size      int64
	createdAt time.Time
}

// Driver implements spi.FormatDriver for OCI Distribution Spec v1.1 / Docker Registry v2
// (Hosted, Proxy, Group, Nexus 3 /repository/{repo}/v2/ and standard Docker /v2/{repo}/).
type Driver struct {
	mu       sync.Mutex
	uploads  map[string]*uploadSession
	spoolDir string
}

var _ spi.FormatDriver = (*Driver)(nil)

func New() *Driver {
	return &Driver{
		uploads:  make(map[string]*uploadSession),
		spoolDir: os.TempDir(),
	}
}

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

// ParsePath validates stored OCI asset paths (blobs/{sha256}, manifests/sha256/{hex}, manifests/tags/{name}/{tag}).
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

// ImportAsset stores migrated OCI blobs and manifests cleanly.
func (d *Driver) ImportAsset(ctx context.Context, rt spi.Runtime, repo domain.Repository, relPath string, contentType string, body io.Reader, expectedSHA256 string) (domain.Asset, error) {
	cleanPath, coord, err := d.ParsePath(relPath)
	if err != nil {
		return domain.Asset{}, err
	}
	if contentType == "" {
		if strings.HasPrefix(cleanPath, "manifests/") {
			contentType = "application/vnd.oci.image.manifest.v1+json"
		} else {
			contentType = "application/octet-stream"
		}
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
		switch r.Method {
		case http.MethodPatch:
			d.handleBlobUploadPatch(w, r, repo, route.imageName, route.ref, v2Prefix)
		case http.MethodPut:
			d.handleBlobUploadComplete(w, r, repo, route.imageName, route.ref, v2Prefix, rt)
		case http.MethodDelete:
			d.handleBlobUploadCancel(w, repo, route.ref)
		default:
			w.Header().Set("Allow", "PATCH, PUT, DELETE")
			writeOCIError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "method not allowed")
		}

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

// --- Blob Upload Handlers ---

func (d *Driver) handleBlobUploadStart(w http.ResponseWriter, r *http.Request, repo domain.Repository, imageName, v2Prefix string, rt spi.Runtime) {
	// Support monolithic upload: POST .../blobs/uploads/?digest=sha256:...
	if digestParam := strings.TrimSpace(r.URL.Query().Get("digest")); digestParam != "" {
		hexDigest, ok := parseSHA256Digest(digestParam)
		if !ok {
			writeOCIError(w, http.StatusBadRequest, "DIGEST_INVALID", "invalid sha256 digest")
			return
		}
		tmpFile, err := os.CreateTemp(d.getSpoolDir(), "arka-oci-mono-*")
		if err != nil {
			writeOCIError(w, http.StatusInternalServerError, "BLOB_UPLOAD_INVALID", "failed to create upload spool")
			return
		}
		tmpPath := tmpFile.Name()
		defer os.Remove(tmpPath)

		hasher := sha256.New()
		if _, err := io.Copy(io.MultiWriter(tmpFile, hasher), r.Body); err != nil {
			_ = tmpFile.Close()
			writeOCIError(w, http.StatusBadRequest, "BLOB_UPLOAD_INVALID", "failed to read upload body")
			return
		}
		gotHex := hex.EncodeToString(hasher.Sum(nil))
		if !strings.EqualFold(gotHex, hexDigest) {
			_ = tmpFile.Close()
			writeOCIError(w, http.StatusBadRequest, "DIGEST_INVALID", fmt.Sprintf("digest mismatch: expected sha256:%s, got sha256:%s", hexDigest, gotHex))
			return
		}
		if _, err := tmpFile.Seek(0, io.SeekStart); err != nil {
			_ = tmpFile.Close()
			writeOCIError(w, http.StatusInternalServerError, "BLOB_UPLOAD_INVALID", "failed to rewind upload spool")
			return
		}
		_, err = rt.PutAsset(r.Context(), spi.PutAssetRequest{
			Repository:     repo,
			RelPath:        "blobs/" + hexDigest,
			ContentType:    "application/octet-stream",
			Body:           tmpFile,
			ExpectedSHA256: hexDigest,
		})
		_ = tmpFile.Close()
		if err != nil {
			writeDomainOCIError(w, err)
			return
		}

		w.Header().Set("Location", fmt.Sprintf("%s/%s/blobs/sha256:%s", v2Prefix, imageName, hexDigest))
		w.Header().Set("Docker-Content-Digest", "sha256:"+hexDigest)
		w.Header().Set("Content-Length", "0")
		w.WriteHeader(http.StatusCreated)
		return
	}

	// Chunked upload session creation
	tmpFile, err := os.CreateTemp(d.getSpoolDir(), "arka-oci-upload-*")
	if err != nil {
		writeOCIError(w, http.StatusInternalServerError, "BLOB_UPLOAD_INVALID", "failed to create upload spool")
		return
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()

	uid := uuid.NewString()
	sess := &uploadSession{
		id:        uid,
		repoID:    repo.ID,
		imageName: imageName,
		filePath:  tmpPath,
		size:      0,
		createdAt: time.Now().UTC(),
	}

	d.mu.Lock()
	if d.uploads == nil {
		d.uploads = make(map[string]*uploadSession)
	}
	d.uploads[uid] = sess
	d.mu.Unlock()

	w.Header().Set("Location", fmt.Sprintf("%s/%s/blobs/uploads/%s", v2Prefix, imageName, uid))
	w.Header().Set("Docker-Upload-UUID", uid)
	w.Header().Set("Range", "0-0")
	w.Header().Set("Content-Length", "0")
	w.WriteHeader(http.StatusAccepted)
}

func (d *Driver) handleBlobUploadPatch(w http.ResponseWriter, r *http.Request, repo domain.Repository, imageName, uid, v2Prefix string) {
	sess := d.getSession(uid, repo.ID)
	if sess == nil {
		writeOCIError(w, http.StatusNotFound, "BLOB_UPLOAD_UNKNOWN", "blob upload session not found")
		return
	}

	sess.mu.Lock()
	defer sess.mu.Unlock()

	f, err := os.OpenFile(sess.filePath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		writeOCIError(w, http.StatusInternalServerError, "BLOB_UPLOAD_INVALID", "failed to open upload spool")
		return
	}
	written, copyErr := io.Copy(f, r.Body)
	closeErr := f.Close()
	if copyErr != nil || closeErr != nil {
		writeOCIError(w, http.StatusBadRequest, "BLOB_UPLOAD_INVALID", "failed to append upload chunk")
		return
	}
	sess.size += written

	rangeEnd := int64(0)
	if sess.size > 0 {
		rangeEnd = sess.size - 1
	}

	w.Header().Set("Location", fmt.Sprintf("%s/%s/blobs/uploads/%s", v2Prefix, imageName, uid))
	w.Header().Set("Docker-Upload-UUID", uid)
	w.Header().Set("Range", fmt.Sprintf("0-%d", rangeEnd))
	w.Header().Set("Content-Length", "0")
	w.WriteHeader(http.StatusAccepted)
}

func (d *Driver) handleBlobUploadComplete(w http.ResponseWriter, r *http.Request, repo domain.Repository, imageName, uid, v2Prefix string, rt spi.Runtime) {
	digestParam := strings.TrimSpace(r.URL.Query().Get("digest"))
	hexDigest, ok := parseSHA256Digest(digestParam)
	if !ok {
		writeOCIError(w, http.StatusBadRequest, "DIGEST_INVALID", "invalid or missing sha256 digest query parameter")
		return
	}

	sess := d.takeSession(uid, repo.ID)
	if sess == nil {
		writeOCIError(w, http.StatusNotFound, "BLOB_UPLOAD_UNKNOWN", "blob upload session not found")
		return
	}

	sess.mu.Lock()
	defer sess.mu.Unlock()
	defer os.Remove(sess.filePath)

	// Append any final chunk bytes carried by the PUT body.
	if r.Body != nil {
		f, err := os.OpenFile(sess.filePath, os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			writeOCIError(w, http.StatusInternalServerError, "BLOB_UPLOAD_INVALID", "failed to open upload spool")
			return
		}
		written, copyErr := io.Copy(f, r.Body)
		closeErr := f.Close()
		if copyErr != nil || closeErr != nil {
			writeOCIError(w, http.StatusBadRequest, "BLOB_UPLOAD_INVALID", "failed to write final upload chunk")
			return
		}
		sess.size += written
	}

	// Verify SHA-256 of complete spool file before committing.
	f, err := os.Open(sess.filePath)
	if err != nil {
		writeOCIError(w, http.StatusInternalServerError, "BLOB_UPLOAD_INVALID", "failed to read upload spool")
		return
	}
	defer f.Close()

	hasher := sha256.New()
	if _, err := io.Copy(hasher, f); err != nil {
		writeOCIError(w, http.StatusInternalServerError, "BLOB_UPLOAD_INVALID", "failed to hash upload spool")
		return
	}
	gotHex := hex.EncodeToString(hasher.Sum(nil))
	if !strings.EqualFold(gotHex, hexDigest) {
		writeOCIError(w, http.StatusBadRequest, "DIGEST_INVALID", fmt.Sprintf("digest mismatch: expected sha256:%s, got sha256:%s", hexDigest, gotHex))
		return
	}

	if _, err := f.Seek(0, io.SeekStart); err != nil {
		writeOCIError(w, http.StatusInternalServerError, "BLOB_UPLOAD_INVALID", "failed to rewind upload spool")
		return
	}

	_, err = rt.PutAsset(r.Context(), spi.PutAssetRequest{
		Repository:     repo,
		RelPath:        "blobs/" + hexDigest,
		ContentType:    "application/octet-stream",
		Body:           f,
		ExpectedSHA256: hexDigest,
	})
	if err != nil {
		writeDomainOCIError(w, err)
		return
	}

	w.Header().Set("Location", fmt.Sprintf("%s/%s/blobs/sha256:%s", v2Prefix, imageName, hexDigest))
	w.Header().Set("Docker-Content-Digest", "sha256:"+hexDigest)
	w.Header().Set("Content-Length", "0")
	w.WriteHeader(http.StatusCreated)
}

func (d *Driver) handleBlobUploadCancel(w http.ResponseWriter, repo domain.Repository, uid string) {
	sess := d.takeSession(uid, repo.ID)
	if sess == nil {
		writeOCIError(w, http.StatusNotFound, "BLOB_UPLOAD_UNKNOWN", "blob upload session not found")
		return
	}
	sess.mu.Lock()
	_ = os.Remove(sess.filePath)
	sess.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (d *Driver) getSpoolDir() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.spoolDir == "" {
		d.spoolDir = os.TempDir()
	}
	return d.spoolDir
}

func (d *Driver) getSession(uid string, repoID domain.RepoID) *uploadSession {
	d.mu.Lock()
	defer d.mu.Unlock()
	sess, ok := d.uploads[uid]
	if !ok || sess.repoID != repoID {
		return nil
	}
	return sess
}

func (d *Driver) takeSession(uid string, repoID domain.RepoID) *uploadSession {
	d.mu.Lock()
	defer d.mu.Unlock()
	sess, ok := d.uploads[uid]
	if !ok || sess.repoID != repoID {
		return nil
	}
	delete(d.uploads, uid)
	return sess
}

// --- Blob Read Handlers ---

func (d *Driver) handleBlobRead(w http.ResponseWriter, r *http.Request, repo domain.Repository, principal domain.Principal, imageName, digest string, rt spi.Runtime) {
	hexDigest, ok := parseSHA256Digest(digest)
	if !ok {
		writeOCIError(w, http.StatusBadRequest, "DIGEST_INVALID", "invalid sha256 digest")
		return
	}
	assetPath := "blobs/" + hexDigest
	upstreamPath := fmt.Sprintf("v2/%s/blobs/sha256:%s", imageName, hexDigest)

	ctx := r.Context()
	switch repo.Type {
	case domain.RepoTypeHosted:
		if !d.tryServeLocalOCI(w, r, repo, assetPath, "application/octet-stream", rt) {
			writeOCIError(w, http.StatusNotFound, "BLOB_UNKNOWN", "blob unknown to registry")
		}
	case domain.RepoTypeProxy:
		if !d.tryProxyBlob(w, r, repo, assetPath, upstreamPath, hexDigest, rt) {
			writeOCIError(w, http.StatusNotFound, "BLOB_UNKNOWN", "blob unknown to registry")
		}
	case domain.RepoTypeGroup:
		members, err := rt.ResolveGroupMembers(ctx, repo, principal)
		if err != nil {
			writeDomainOCIError(w, err)
			return
		}
		for _, m := range members {
			if m.Type == domain.RepoTypeHosted && d.tryServeLocalOCI(w, r, m, assetPath, "application/octet-stream", rt) {
				return
			}
			if m.Type == domain.RepoTypeProxy && d.tryProxyBlob(w, r, m, assetPath, upstreamPath, hexDigest, rt) {
				return
			}
		}
		writeOCIError(w, http.StatusNotFound, "BLOB_UNKNOWN", "blob unknown to registry")
	}
}

func (d *Driver) tryProxyBlob(w http.ResponseWriter, r *http.Request, repo domain.Repository, assetPath, upstreamPath, hexDigest string, rt spi.Runtime) bool {
	if d.tryServeLocalOCI(w, r, repo, assetPath, "application/octet-stream", rt) {
		return true
	}
	up, err := rt.FetchUpstream(r.Context(), repo, upstreamPath)
	if err != nil {
		return false
	}
	defer up.Body.Close()
	if up.StatusCode != http.StatusOK {
		return false
	}
	ct := up.ContentType
	if ct == "" {
		ct = "application/octet-stream"
	}
	_, err = rt.PutAsset(r.Context(), spi.PutAssetRequest{
		Repository:     repo,
		RelPath:        assetPath,
		ContentType:    ct,
		Body:           up.Body,
		ExpectedSHA256: hexDigest,
		UpstreamETag:   up.ETag,
		IsProxyCache:   true,
	})
	if err != nil {
		return false
	}
	return d.tryServeLocalOCI(w, r, repo, assetPath, "application/octet-stream", rt)
}

// --- Manifest Handlers ---

func (d *Driver) handleManifestPut(w http.ResponseWriter, r *http.Request, repo domain.Repository, imageName, ref, v2Prefix string, rt spi.Runtime) {
	ctx := r.Context()
	rawManifest, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))
	if err != nil {
		writeOCIError(w, http.StatusBadRequest, "MANIFEST_INVALID", "failed to read manifest body")
		return
	}
	if len(rawManifest) == 0 {
		writeOCIError(w, http.StatusBadRequest, "MANIFEST_INVALID", "manifest body cannot be empty")
		return
	}

	sum := sha256.Sum256(rawManifest)
	computedHex := hex.EncodeToString(sum[:])

	isDigest := false
	if reqHex, ok := parseSHA256Digest(ref); ok {
		isDigest = true
		if !strings.EqualFold(reqHex, computedHex) {
			writeOCIError(w, http.StatusBadRequest, "DIGEST_INVALID", fmt.Sprintf("manifest digest mismatch: expected sha256:%s, got sha256:%s", reqHex, computedHex))
			return
		}
	} else if !tagNameRe.MatchString(ref) {
		writeOCIError(w, http.StatusBadRequest, "TAG_INVALID", fmt.Sprintf("invalid manifest tag %q", ref))
		return
	}

	ct := strings.TrimSpace(r.Header.Get("Content-Type"))
	if ct == "" {
		ct = "application/vnd.oci.image.manifest.v1+json"
	}

	// Always store manifest by digest at manifests/sha256/{hex}.
	digestCoord := buildCoord(imageName, "sha256:"+computedHex)
	if _, err := rt.PutAsset(ctx, spi.PutAssetRequest{
		Repository:     repo,
		RelPath:        "manifests/sha256/" + computedHex,
		ContentType:    ct,
		Body:           bytes.NewReader(rawManifest),
		Coordinate:     digestCoord,
		ExpectedSHA256: computedHex,
	}); err != nil {
		writeDomainOCIError(w, err)
		return
	}

	// If reference is a tag, also store at manifests/tags/{name}/{tag} with Coordinate{Namespace: imageName, Name: imageName, Version: reference}.
	if !isDigest {
		tagCoord := buildCoord(imageName, ref)
		if _, err := rt.PutAsset(ctx, spi.PutAssetRequest{
			Repository:     repo,
			RelPath:        fmt.Sprintf("manifests/tags/%s/%s", imageName, ref),
			ContentType:    ct,
			Body:           bytes.NewReader(rawManifest),
			Coordinate:     tagCoord,
			ExpectedSHA256: computedHex,
		}); err != nil {
			writeDomainOCIError(w, err)
			return
		}
	}

	w.Header().Set("Location", fmt.Sprintf("%s/%s/manifests/sha256:%s", v2Prefix, imageName, computedHex))
	w.Header().Set("Docker-Content-Digest", "sha256:"+computedHex)
	w.Header().Set("Content-Length", "0")
	w.WriteHeader(http.StatusCreated)
}

func (d *Driver) handleManifestRead(w http.ResponseWriter, r *http.Request, repo domain.Repository, principal domain.Principal, imageName, ref string, rt spi.Runtime) {
	assetPath, ok := manifestAssetPath(imageName, ref)
	if !ok {
		writeOCIError(w, http.StatusBadRequest, "MANIFEST_INVALID", "invalid manifest reference")
		return
	}
	upstreamPath := fmt.Sprintf("v2/%s/manifests/%s", imageName, ref)

	ctx := r.Context()
	switch repo.Type {
	case domain.RepoTypeHosted:
		if !d.tryServeLocalOCI(w, r, repo, assetPath, "application/vnd.oci.image.manifest.v1+json", rt) {
			writeOCIError(w, http.StatusNotFound, "MANIFEST_UNKNOWN", "manifest unknown")
		}
	case domain.RepoTypeProxy:
		if !d.tryProxyManifest(w, r, repo, imageName, ref, assetPath, upstreamPath, rt) {
			writeOCIError(w, http.StatusNotFound, "MANIFEST_UNKNOWN", "manifest unknown")
		}
	case domain.RepoTypeGroup:
		members, err := rt.ResolveGroupMembers(ctx, repo, principal)
		if err != nil {
			writeDomainOCIError(w, err)
			return
		}
		for _, m := range members {
			if m.Type == domain.RepoTypeHosted && d.tryServeLocalOCI(w, r, m, assetPath, "application/vnd.oci.image.manifest.v1+json", rt) {
				return
			}
			if m.Type == domain.RepoTypeProxy && d.tryProxyManifest(w, r, m, imageName, ref, assetPath, upstreamPath, rt) {
				return
			}
		}
		writeOCIError(w, http.StatusNotFound, "MANIFEST_UNKNOWN", "manifest unknown")
	}
}

func (d *Driver) tryProxyManifest(w http.ResponseWriter, r *http.Request, repo domain.Repository, imageName, ref, assetPath, upstreamPath string, rt spi.Runtime) bool {
	if d.tryServeLocalOCI(w, r, repo, assetPath, "application/vnd.oci.image.manifest.v1+json", rt) {
		return true
	}
	ctx := r.Context()
	up, err := rt.FetchUpstream(ctx, repo, upstreamPath)
	if err != nil {
		return false
	}
	defer up.Body.Close()
	if up.StatusCode != http.StatusOK {
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(up.Body, 16<<20))
	if err != nil {
		return false
	}
	sum := sha256.Sum256(raw)
	hexDigest := hex.EncodeToString(sum[:])
	ct := up.ContentType
	if ct == "" {
		ct = "application/vnd.oci.image.manifest.v1+json"
	}

	_, err = rt.PutAsset(ctx, spi.PutAssetRequest{
		Repository:     repo,
		RelPath:        "manifests/sha256/" + hexDigest,
		ContentType:    ct,
		Body:           bytes.NewReader(raw),
		Coordinate:     buildCoord(imageName, "sha256:"+hexDigest),
		ExpectedSHA256: hexDigest,
		UpstreamETag:   up.ETag,
		IsProxyCache:   true,
	})
	if err != nil {
		return false
	}

	if _, isDig := parseSHA256Digest(ref); !isDig {
		_, err = rt.PutAsset(ctx, spi.PutAssetRequest{
			Repository:     repo,
			RelPath:        fmt.Sprintf("manifests/tags/%s/%s", imageName, ref),
			ContentType:    ct,
			Body:           bytes.NewReader(raw),
			Coordinate:     buildCoord(imageName, ref),
			ExpectedSHA256: hexDigest,
			UpstreamETag:   up.ETag,
			IsProxyCache:   true,
		})
		if err != nil {
			return false
		}
	}

	return d.tryServeLocalOCI(w, r, repo, assetPath, ct, rt)
}

func (d *Driver) tryServeLocalOCI(w http.ResponseWriter, r *http.Request, repo domain.Repository, assetPath, defaultCT string, rt spi.Runtime) bool {
	ctx := r.Context()
	if r.Method == http.MethodHead {
		asset, err := rt.HeadAsset(ctx, repo, assetPath)
		if err != nil {
			return false
		}
		setOCIHeaders(w, asset, defaultCT)
		w.WriteHeader(http.StatusOK)
		return true
	}
	asset, rc, err := rt.GetAsset(ctx, repo, assetPath)
	if err != nil {
		return false
	}
	defer rc.Close()
	setOCIHeaders(w, asset, defaultCT)
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, rc)
	return true
}

// --- Tags List Handler ---

func (d *Driver) handleTagsList(w http.ResponseWriter, r *http.Request, repo domain.Repository, principal domain.Principal, imageName string, rt spi.Runtime) {
	ctx := r.Context()
	prefix := fmt.Sprintf("manifests/tags/%s/", imageName)
	tagSet := make(map[string]struct{})

	collectLocal := func(target domain.Repository) error {
		assets, err := rt.ListAssets(ctx, target.ID, prefix, 10000)
		if err != nil {
			return err
		}
		for _, a := range assets {
			tag := strings.TrimPrefix(a.Path, prefix)
			if tag != "" && !strings.Contains(tag, "/") {
				tagSet[tag] = struct{}{}
			}
		}
		return nil
	}

	collectProxy := func(target domain.Repository) {
		_ = collectLocal(target)
		up, err := rt.FetchUpstream(ctx, target, fmt.Sprintf("v2/%s/tags/list", imageName))
		if err != nil {
			return
		}
		defer up.Body.Close()
		if up.StatusCode != http.StatusOK {
			return
		}
		var resp struct {
			Tags []string `json:"tags"`
		}
		if json.NewDecoder(io.LimitReader(up.Body, 4<<20)).Decode(&resp) == nil {
			for _, t := range resp.Tags {
				if t != "" {
					tagSet[t] = struct{}{}
				}
			}
		}
	}

	switch repo.Type {
	case domain.RepoTypeHosted:
		if err := collectLocal(repo); err != nil {
			writeDomainOCIError(w, err)
			return
		}
	case domain.RepoTypeProxy:
		collectProxy(repo)
	case domain.RepoTypeGroup:
		members, err := rt.ResolveGroupMembers(ctx, repo, principal)
		if err != nil {
			writeDomainOCIError(w, err)
			return
		}
		for _, m := range members {
			switch m.Type {
			case domain.RepoTypeHosted:
				_ = collectLocal(m)
			case domain.RepoTypeProxy:
				collectProxy(m)
			}
		}
	}

	tags := make([]string, 0, len(tagSet))
	for t := range tagSet {
		tags = append(tags, t)
	}
	sort.Strings(tags)

	body, _ := json.Marshal(struct {
		Name string   `json:"name"`
		Tags []string `json:"tags"`
	}{
		Name: imageName,
		Tags: tags,
	})
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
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

func setOCIHeaders(w http.ResponseWriter, asset domain.Asset, defaultCT string) {
	ct := asset.ContentType
	if ct == "" {
		ct = defaultCT
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Length", strconv.FormatInt(asset.SizeBytes, 10))
	if asset.SHA256 != "" {
		digest := "sha256:" + asset.SHA256
		w.Header().Set("Docker-Content-Digest", digest)
		w.Header().Set("ETag", fmt.Sprintf(`"%s"`, digest))
	}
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
	if de, ok := domain.AsError(err); ok {
		code := "UNKNOWN"
		switch de.Code {
		case domain.ErrCodeUnauthorized:
			code = "UNAUTHORIZED"
			w.Header().Set("WWW-Authenticate", BuildBearerChallenge(baseURL, scope))
		case domain.ErrCodeForbidden:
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
