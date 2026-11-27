package oci

import (
	"fmt"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"net/http"
	"strconv"
	"strings"
)

func finishedUpload(w http.ResponseWriter, base, image, digest string) {
	w.Header().Set("Location", fmt.Sprintf("%s/%s/blobs/sha256:%s", base, image, digest))
	w.Header().Set("Docker-Content-Digest", "sha256:"+digest)
	w.Header().Set("Content-Length", "0")
	w.WriteHeader(http.StatusCreated)
}
func uploadHeaders(w http.ResponseWriter, base, image string, u domain.UploadSession) {
	w.Header().Set("Docker-Upload-UUID", u.ID.String())
	w.Header().Set("Location", fmt.Sprintf("%s/%s/blobs/uploads/%s?offset=%d", base, image, u.ID, u.Offset))
	w.Header().Set("Range", fmt.Sprintf("0-%d", max(int64(0), u.Offset-1)))
}
func (d *Driver) handleBlobUploadStart(w http.ResponseWriter, r *http.Request, repo domain.Repository, image, base string, rt spi.Runtime) {
	if value := r.URL.Query().Get("digest"); value != "" {
		digest, ok := parseSHA256Digest(value)
		if !ok {
			writeOCIError(w, 400, "DIGEST_INVALID", "invalid sha256 digest")
			return
		}
		_, err := rt.PutAsset(r.Context(), spi.PutAssetRequest{Repository: repo, RelPath: "blobs/" + digest, Body: spi.VerifiedUploadBody(r.Body, digest), ExpectedSHA256: digest, ContentType: "application/octet-stream"})
		if err != nil {
			writeDomainOCIError(w, err)
			return
		}
		finishedUpload(w, base, image, digest)
		return
	}
	uploads, ok := rt.(spi.UploadRuntime)
	if !ok {
		writeDomainOCIError(w, domain.InvalidState("upload sessions unavailable"))
		return
	}
	u, err := uploads.StartUpload(r.Context(), repo, image)
	if err == nil && r.ContentLength != 0 {
		u, err = uploads.WriteUpload(r.Context(), repo, image, u.ID, 0, r.ContentLength, r.Body, "", "")
	}
	if err != nil {
		writeDomainOCIError(w, err)
		return
	}
	uploadHeaders(w, base, image, u)
	w.WriteHeader(http.StatusAccepted)
}

func uploadRange(r *http.Request, offset int64) (int64, int64, error) {
	if value, ok := r.URL.Query()["offset"]; ok {
		if len(value) != 1 {
			return 0, 0, domain.InvalidInput("invalid upload offset")
		}
		start, err := strconv.ParseInt(value[0], 10, 64)
		if err != nil || start < 0 {
			return 0, 0, domain.InvalidInput("invalid upload offset")
		}
		offset = start
	}
	length := r.ContentLength
	if h := r.Header.Get("Content-Range"); h != "" {
		a, b, ok := strings.Cut(h, "-")
		start, err := strconv.ParseInt(a, 10, 64)
		end, err2 := strconv.ParseInt(b, 10, 64)
		if !ok || err != nil || err2 != nil || start < 0 || end < start || end-start == 1<<63-1 {
			return 0, 0, domain.InvalidInput("invalid upload content range")
		}
		if r.URL.Query().Has("offset") && start != offset {
			return 0, 0, domain.Conflict("upload offset mismatch")
		}
		offset = start
		length = end - start + 1
	}
	return offset, length, nil
}
func (d *Driver) handleUploadSession(w http.ResponseWriter, r *http.Request, repo domain.Repository, route ociRoute, base string, rt spi.Runtime) {
	uploads, ok := rt.(spi.UploadRuntime)
	if !ok {
		writeDomainOCIError(w, domain.InvalidState("upload sessions unavailable"))
		return
	}
	id, err := domain.ParseUploadID(route.ref)
	if err != nil {
		writeOCIError(w, 404, "BLOB_UPLOAD_UNKNOWN", "invalid upload session")
		return
	}
	ctx := r.Context()
	u, err := uploads.InspectUpload(ctx, repo, route.imageName, id)
	if err != nil {
		writeDomainOCIError(w, err)
		return
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if u.Digest != "" || u.Cancelled {
			writeOCIError(w, 404, "BLOB_UPLOAD_UNKNOWN", "upload no longer active")
			return
		}
		uploadHeaders(w, base, route.imageName, u)
		w.WriteHeader(http.StatusNoContent)
	case http.MethodDelete:
		if err = uploads.CancelUpload(ctx, repo, route.imageName, id); err != nil {
			writeDomainOCIError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case http.MethodPatch, http.MethodPut:
		var key, digest string
		if r.Method == http.MethodPut {
			digest, ok = parseSHA256Digest(r.URL.Query().Get("digest"))
			if !ok {
				writeOCIError(w, 400, "DIGEST_INVALID", "missing or invalid sha256 digest")
				return
			}
			key = "blobs/" + digest
		}
		offset, length, err := uploadRange(r, u.Offset)
		if err == nil {
			u, err = uploads.WriteUpload(ctx, repo, route.imageName, id, offset, length, r.Body, key, digest)
		}
		if err != nil {
			if de, ok := domain.AsError(err); ok && de.Code == domain.ErrCodeConflict && de.Message == "upload offset mismatch" {
				if current, e := uploads.InspectUpload(ctx, repo, route.imageName, id); e == nil {
					uploadHeaders(w, base, route.imageName, current)
				}
				writeOCIError(w, 416, "BLOB_UPLOAD_INVALID", de.Message)
				return
			}
			writeDomainOCIError(w, err)
			return
		}
		if digest != "" {
			finishedUpload(w, base, route.imageName, digest)
			return
		}
		uploadHeaders(w, base, route.imageName, u)
		w.WriteHeader(http.StatusAccepted)
	default:
		w.Header().Set("Allow", "GET, HEAD, PATCH, PUT, DELETE")
		writeOCIError(w, 405, "UNSUPPORTED", "method not allowed")
	}
}
