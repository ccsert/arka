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
		if !d.tryHostedManifest(w, r, repo, imageName, ref, assetPath, rt) {
			writeOCIError(w, http.StatusNotFound, "MANIFEST_UNKNOWN", "manifest unknown")
		}
	case domain.RepoTypeProxy:
		if !d.tryProxyManifest(w, r, repo, imageName, ref, assetPath, upstreamPath, rt) {
			writeOCIError(w, http.StatusNotFound, "MANIFEST_UNKNOWN", "manifest unknown")
		}
	case domain.RepoTypeGroup:
		members, err := rt.ResolveGroupMembers(spi.ProtocolDiscoveryContext(ctx, rt), repo, principal)
		if err != nil {
			writeDomainOCIError(w, err)
			return
		}
		for _, m := range members {
			if tagNameRe.MatchString(ref) {
				visible, err := visibleListingAsset(ctx, rt, m, principal, assetPath)
				if err != nil {
					writeDomainOCIError(w, err)
					return
				}
				if !visible {
					continue
				}
			}
			if m.Type == domain.RepoTypeHosted && d.tryHostedManifest(w, r, m, imageName, ref, assetPath, rt) {
				return
			}
			if m.Type == domain.RepoTypeProxy && d.tryProxyManifest(w, r, m, imageName, ref, assetPath, upstreamPath, rt) {
				return
			}
		}
		writeOCIError(w, http.StatusNotFound, "MANIFEST_UNKNOWN", "manifest unknown")
	}
}

func (d *Driver) tryHostedManifest(w http.ResponseWriter, r *http.Request, repo domain.Repository, image, ref, legacyPath string, rt spi.Runtime) bool {
	digest, ok := parseSHA256Digest(ref)
	if !ok {
		return d.tryServeLocalOCI(w, r, repo, legacyPath, defaultManifestContentType, rt)
	}
	var denied error
	for _, key := range manifestDigestPaths(image, digest) {
		if key == globalManifestPrefix+digest {
			// The marker only suppresses this image's fallback to a shared legacy row.
			deleted, err := hasDigestDeletion(r.Context(), rt, repo, image, digest)
			if err != nil {
				writeDomainOCIError(w, err)
				return true
			}
			if deleted {
				return false
			}
		}
		err := spi.ServeAsset(w, r, rt, repo, key, ociAssetOptions(key, defaultManifestContentType))
		switch {
		case err == nil:
			return true
		case domain.IsCode(err, domain.ErrCodeNotFound):
		case domain.IsCode(err, domain.ErrCodeForbidden):
			denied = err
		default:
			writeDomainOCIError(w, err)
			return true
		}
	}
	if denied != nil {
		writeDomainOCIError(w, denied)
		return true
	}
	return false
}

func (d *Driver) tryProxyManifest(w http.ResponseWriter, r *http.Request, repo domain.Repository, imageName, ref, assetPath, upstreamPath string, rt spi.Runtime) bool {
	ctx := r.Context()
	digest, isDigest := parseSHA256Digest(ref)
	asset, found, err := spi.ResolveProxyAsset(ctx, rt, repo, assetPath, spi.ProxyCacheOptions{
		Mutable:        !isDigest,
		Coordinate:     buildCoord(imageName, ref),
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
	if err != nil {
		return writeProxyManifestLimit(w, err)
	}
	if !found {
		if !isDigest {
			return false
		}
		// The normal digest lookup checks access and routing first. A
		// tag-derived cache entry can still serve when upstream has no digest URL.
		alias := tagAliasPath(imageName, digest)
		cached, err := rt.HeadAsset(ctx, repo, alias)
		if err != nil {
			return false
		}
		if cached.SizeBytes > maxManifestBytes {
			return writeProxyManifestLimit(w, manifestTooLarge())
		}
		return d.tryServeLocalOCI(w, r, repo, alias, defaultManifestContentType, rt)
	}
	if asset.SizeBytes > maxManifestBytes {
		return writeProxyManifestLimit(w, manifestTooLarge())
	}
	if !isDigest {
		if err := cacheManifestDigest(ctx, repo, imageName, asset, rt); err != nil {
			return writeProxyManifestLimit(w, err)
		}
	}
	return d.tryServeLocalOCI(w, r, repo, assetPath, defaultManifestContentType, rt)
}

func writeProxyManifestLimit(w http.ResponseWriter, err error) bool {
	var limit *http.MaxBytesError
	de, ok := domain.AsError(err)
	if errors.As(err, &limit) || ok && de.Status == http.StatusRequestEntityTooLarge {
		writeOCIError(w, http.StatusRequestEntityTooLarge, "MANIFEST_INVALID", manifestTooLarge().Message)
		return true
	}
	return false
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
