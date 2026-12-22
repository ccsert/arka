package oci

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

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
		found, err := d.tryProxyBlob(w, r, repo, assetPath, upstreamPath, hexDigest, rt)
		if err != nil {
			writeDomainOCIError(w, err)
		} else if !found {
			writeOCIError(w, http.StatusNotFound, "BLOB_UNKNOWN", "blob unknown to registry")
		}
	case domain.RepoTypeGroup:
		members, err := rt.ResolveGroupMembers(ctx, repo, principal)
		if err != nil {
			writeDomainOCIError(w, err)
			return
		}
		var firstError error
		for _, m := range members {
			if m.Type == domain.RepoTypeHosted && d.tryServeLocalOCI(w, r, m, assetPath, "application/octet-stream", rt) {
				return
			}
			if m.Type == domain.RepoTypeProxy {
				found, err := d.tryProxyBlob(w, r, m, assetPath, upstreamPath, hexDigest, rt)
				if found {
					if err != nil {
						writeDomainOCIError(w, err)
					}
					return
				}
				if firstError == nil && err != nil && !domain.IsCode(err, domain.ErrCodeForbidden) && !domain.IsCode(err, domain.ErrCodeNotFound) {
					firstError = err
				}
			}
		}
		if firstError != nil {
			writeDomainOCIError(w, firstError)
			return
		}
		writeOCIError(w, http.StatusNotFound, "BLOB_UNKNOWN", "blob unknown to registry")
	}
}

func (d *Driver) tryProxyBlob(w http.ResponseWriter, r *http.Request, repo domain.Repository, assetPath, upstreamPath, hexDigest string, rt spi.Runtime) (bool, error) {
	return spi.ServeProxyDownload(w, r, rt, repo, assetPath, spi.ProxyCacheOptions{
		UpstreamPaths:  []string{upstreamPath},
		ExpectedSHA256: hexDigest,
		ContentType:    "application/octet-stream",
	}, ociAssetOptions(assetPath, "application/octet-stream"))
}

// --- Manifest Handlers ---

func (d *Driver) handleManifestPut(w http.ResponseWriter, r *http.Request, repo domain.Repository, imageName, ref, v2Prefix string, rt spi.Runtime) {
	ctx := r.Context()
	rawManifest, err := readManifest(r.Body)
	if err != nil {
		if de, ok := domain.AsError(err); ok && de.Status == http.StatusRequestEntityTooLarge {
			writeOCIError(w, de.Status, "MANIFEST_INVALID", de.Message)
			return
		}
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

	ct := manifestContentType(r.Header.Get("Content-Type"))
	subject, descriptor, err := describeReferrer(rawManifest, ct, computedHex)
	if err != nil {
		writeOCIError(w, http.StatusBadRequest, "MANIFEST_INVALID", err.Error())
		return
	}

	err = domain.Publish(ctx, rt, repo.ID, func(ctx context.Context) error {
		// A digest publication has its own key even when the same bytes were tagged.
		digestPath := publishedManifestDigestPath(imageName, computedHex)
		if !isDigest {
			digestPath = tagAliasPath(imageName, computedHex)
		}
		digestCoord := buildCoord(imageName, "sha256:"+computedHex)
		if _, err := rt.PutAsset(ctx, spi.PutAssetRequest{
			Repository:     repo,
			RelPath:        digestPath,
			ContentType:    ct,
			Body:           bytes.NewReader(rawManifest),
			Coordinate:     digestCoord,
			ExpectedSHA256: computedHex,
		}); err != nil {
			return err
		}

		sourcePath := digestPath
		// If reference is a tag, also store at manifests/tags/{name}/{tag} with Coordinate{Namespace: imageName, Name: imageName, Version: reference}.
		if !isDigest {
			tagCoord := buildCoord(imageName, ref)
			if subject != "" {
				tagCoord.RoleOverride = spi.Evidence
			}
			sourcePath = fmt.Sprintf("manifests/tags/%s/%s", imageName, ref)
			if _, err := rt.PutAsset(ctx, spi.PutAssetRequest{
				Repository:     repo,
				RelPath:        sourcePath,
				ContentType:    ct,
				Body:           bytes.NewReader(rawManifest),
				Coordinate:     tagCoord,
				ExpectedSHA256: computedHex,
			}); err != nil {
				return err
			}
		}

		if subject != "" {
			derivedCtx := ctx
			if _, bound := spi.AssetMutationSource(ctx, repo.ID); !bound {
				derivedCtx = spi.WithAssetMutationSource(ctx, repo.ID, sourcePath)
			}
			if err := putReferrer(derivedCtx, rt, repo, imageName, subject, descriptor); err != nil {
				return err
			}
		}
		return clearDigestDeletion(ctx, rt, repo, imageName, computedHex)
	})
	if err != nil {
		writeDomainOCIError(w, err)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("%s/%s/manifests/sha256:%s", v2Prefix, imageName, computedHex))
	w.Header().Set("Docker-Content-Digest", "sha256:"+computedHex)
	if subject != "" {
		w.Header().Set("OCI-Subject", "sha256:"+subject)
	}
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

	var err error = domain.NotFound("manifest unknown")
	switch repo.Type {
	case domain.RepoTypeHosted, domain.RepoTypeProxy:
		err = serveManifestMember(w, r, repo, imageName, ref, assetPath, upstreamPath, rt)
	case domain.RepoTypeGroup:
		members, groupErr := rt.ResolveGroupMembers(spi.ProtocolDiscoveryContext(r.Context(), rt), repo, principal)
		if groupErr != nil {
			writeDomainOCIError(w, groupErr)
			return
		}
		var denied error
		_, isDigest := parseSHA256Digest(ref)
		for _, member := range members {
			if !isDigest {
				visible, authErr := visibleListingAsset(r.Context(), rt, member, principal, assetPath)
				if authErr != nil {
					writeDomainOCIError(w, authErr)
					return
				}
				if !visible {
					continue
				}
			}
			memberErr := serveManifestMember(w, r, member, imageName, ref, assetPath, upstreamPath, rt)
			switch {
			case domain.IsCode(memberErr, domain.ErrCodeNotFound):
			case isDigest && isManifestAccessDenied(memberErr):
				denied = memberErr
			default:
				writeManifestReadError(w, memberErr)
				return
			}
		}
		if denied != nil {
			err = denied
		}
	}
	writeManifestReadError(w, err)
}

func serveManifestMember(w http.ResponseWriter, r *http.Request, repo domain.Repository, image, ref, assetPath, upstreamPath string, rt spi.Runtime) error {
	digest, isDigest := parseSHA256Digest(ref)
	switch repo.Type {
	case domain.RepoTypeHosted:
		if isDigest {
			return serveManifestDigestPaths(w, r, repo, image, digest, manifestDigestPaths(image, digest), rt)
		}
		return spi.ServeAsset(w, r, rt, repo, assetPath, ociAssetOptions(assetPath, defaultManifestContentType))
	case domain.RepoTypeProxy:
		return serveProxyManifest(w, r, repo, image, ref, assetPath, upstreamPath, digest, rt)
	default:
		return domain.NotFound("manifest unknown")
	}
}

func serveManifestDigestPaths(w http.ResponseWriter, r *http.Request, repo domain.Repository, image, digest string, paths []string, rt spi.Runtime) error {
	var denied error
	ctx := r.Context()
	for _, key := range paths {
		if key == globalManifestPrefix+digest {
			// The marker only suppresses this image's fallback to a shared legacy row.
			deleted, err := hasDigestDeletion(ctx, rt, repo, image, digest)
			if err != nil {
				return err
			}
			if deleted {
				return domain.NotFound("manifest unknown")
			}
		}
		if repo.Type == domain.RepoTypeProxy {
			cached, err := rt.HeadAsset(ctx, repo, key)
			switch {
			case domain.IsCode(err, domain.ErrCodeNotFound):
				continue
			case isManifestAccessDenied(err):
				denied = err
				continue
			case err != nil:
				return err
			case cached.SizeBytes > maxManifestBytes:
				return manifestTooLarge()
			}
		}
		opts := ociAssetOptions(key, defaultManifestContentType)
		opts.ExpectedSHA256 = digest
		err := spi.ServeAsset(w, r, rt, repo, key, opts)
		switch {
		case domain.IsCode(err, domain.ErrCodeNotFound):
		case isManifestAccessDenied(err):
			denied = err
		default:
			return err
		}
	}
	if denied != nil {
		return denied
	}
	return domain.NotFound("manifest unknown")
}

func isManifestAccessDenied(err error) bool {
	return domain.IsCode(err, domain.ErrCodeForbidden) || domain.IsCode(err, domain.ErrCodeQuarantined)
}

func serveProxyManifest(w http.ResponseWriter, r *http.Request, repo domain.Repository, image, ref, assetPath, upstreamPath, digest string, rt spi.Runtime) error {
	ctx := r.Context()
	asset, found, err := spi.ResolveProxyAsset(ctx, rt, repo, assetPath, spi.ProxyCacheOptions{
		Mutable:        digest == "",
		Coordinate:     buildCoord(image, ref),
		UpstreamPaths:  []string{upstreamPath},
		ExpectedSHA256: digest,
		ContentType:    defaultManifestContentType,
		MaxBytes:       maxManifestBytes,
		PreparePayload: func(contentType string, body io.Reader) (string, io.Reader, error) {
			raw, err := readManifest(body)
			if err != nil {
				return "", nil, err
			}
			return manifestContentType(contentType), bytes.NewReader(raw), nil
		},
	})
	if !found || err != nil {
		if digest != "" && (err == nil || proxyManifestUnavailable(err)) {
			// The canonical lookup checks routing and authorization first.
			// On an upstream miss or offline cache miss, try only local keys.
			paths := manifestDigestPaths(image, digest)
			return serveManifestDigestPaths(w, r, repo, image, digest, paths[:len(paths)-1], rt)
		}
		if isManifestAccessDenied(err) || isManifestLimit(err) {
			return err
		}
		return domain.NotFound("manifest unknown")
	}
	if asset.SizeBytes > maxManifestBytes {
		return manifestTooLarge()
	}
	if digest == "" {
		if err := cacheManifestDigest(ctx, repo, image, asset, rt); err != nil {
			if domain.IsCode(err, domain.ErrCodeForbidden) || isManifestLimit(err) {
				return err
			}
			return domain.NotFound("manifest unknown")
		}
	}
	return spi.ServeAsset(w, r, rt, repo, assetPath, ociAssetOptions(assetPath, defaultManifestContentType))
}

func proxyManifestUnavailable(err error) bool {
	de, ok := domain.AsError(err)
	return ok && de.Code == domain.ErrCodeUpstreamError && de.Status == http.StatusServiceUnavailable
}

func isManifestLimit(err error) bool {
	var limit *http.MaxBytesError
	de, ok := domain.AsError(err)
	return errors.As(err, &limit) || ok && de.Status == http.StatusRequestEntityTooLarge
}

func writeManifestReadError(w http.ResponseWriter, err error) {
	switch {
	case err == nil:
	case domain.IsCode(err, domain.ErrCodeNotFound):
		writeOCIError(w, http.StatusNotFound, "MANIFEST_UNKNOWN", "manifest unknown")
	case isManifestLimit(err):
		writeOCIError(w, http.StatusRequestEntityTooLarge, "MANIFEST_INVALID", manifestTooLarge().Message)
	default:
		writeDomainOCIError(w, err)
	}
}

// cacheManifestDigest keeps a tag's verified manifest available by digest after the tag moves.
func cacheManifestDigest(ctx context.Context, repo domain.Repository, imageName string, asset domain.Asset, rt spi.Runtime) error {
	if _, err := rt.HeadAsset(ctx, repo, tagAliasPath(imageName, asset.SHA256)); err == nil {
		return nil
	}
	current, body, err := rt.GetAsset(ctx, repo, asset.Path)
	if err != nil {
		return err
	}
	defer body.Close()
	if current.SizeBytes > maxManifestBytes {
		return manifestTooLarge()
	}
	raw, err := readManifest(body)
	if err != nil {
		return err
	}
	_, err = rt.PutAsset(ctx, spi.PutAssetRequest{
		Repository:     repo,
		RelPath:        tagAliasPath(imageName, current.SHA256),
		ContentType:    manifestContentType(current.ContentType),
		Body:           bytes.NewReader(raw),
		Coordinate:     buildCoord(imageName, "sha256:"+current.SHA256),
		ExpectedSHA256: current.SHA256,
		IsProxyCache:   true,
	})
	return err
}

func (d *Driver) tryServeLocalOCI(w http.ResponseWriter, r *http.Request, repo domain.Repository, assetPath, defaultCT string, rt spi.Runtime) bool {
	err := spi.ServeAsset(w, r, rt, repo, assetPath, ociAssetOptions(assetPath, defaultCT))
	if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
		writeDomainOCIError(w, err)
		return true
	}
	return err == nil
}

func ociAssetOptions(assetPath, defaultCT string) spi.ServeAssetOptions {
	return spi.ServeAssetOptions{
		AllowPresignRedirect: strings.HasPrefix(assetPath, "blobs/"),
		RangeError: func(w http.ResponseWriter) {
			writeOCIError(w, http.StatusRequestedRangeNotSatisfiable, "UNKNOWN", "requested range not satisfiable")
		},
		AssetHeaders: func(headers http.Header, asset domain.Asset) {
			if asset.ContentType == "" {
				headers.Set("Content-Type", defaultCT)
			} else if strings.HasPrefix(assetPath, "manifests/") {
				headers.Set("Content-Type", manifestContentType(asset.ContentType))
			}
			if asset.SHA256 != "" {
				digest := "sha256:" + asset.SHA256
				headers.Set("Docker-Content-Digest", digest)
				headers.Set("ETag", fmt.Sprintf(`"%s"`, digest))
			}
		},
	}
}
