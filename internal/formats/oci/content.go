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
	"sort"
	"strconv"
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

	err = domain.Publish(ctx, rt, repo.ID, func(ctx context.Context) error {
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

		return nil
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
		members, err := rt.ResolveGroupMembers(ctx, repo, principal)
		if err != nil {
			writeDomainOCIError(w, err)
			return
		}
		for _, m := range members {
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
	const defaultContentType = "application/vnd.oci.image.manifest.v1+json"
	if digest, ok := parseSHA256Digest(ref); ok {
		if d.tryServeLocalOCI(w, r, repo, namedManifestDigestPath(image, digest), defaultContentType, rt) {
			return true
		}
	}
	return d.tryServeLocalOCI(w, r, repo, legacyPath, defaultContentType, rt)
}

func (d *Driver) tryProxyManifest(w http.ResponseWriter, r *http.Request, repo domain.Repository, imageName, ref, assetPath, upstreamPath string, rt spi.Runtime) bool {
	ctx := r.Context()
	digest, isDigest := parseSHA256Digest(ref)
	const defaultContentType = "application/vnd.oci.image.manifest.v1+json"
	asset, found, err := spi.ResolveProxyAsset(ctx, rt, repo, assetPath, spi.ProxyCacheOptions{
		Mutable:        !isDigest,
		Coordinate:     buildCoord(imageName, ref),
		UpstreamPaths:  []string{upstreamPath},
		ExpectedSHA256: digest,
		ContentType:    defaultContentType,
		MaxBytes:       16 << 20,
	})
	if err != nil || !found {
		return false
	}
	if !isDigest && !cacheManifestDigest(ctx, repo, imageName, asset, rt) {
		return false
	}
	return d.tryServeLocalOCI(w, r, repo, assetPath, defaultContentType, rt)
}

// cacheManifestDigest keeps a tag's verified manifest available by digest after the tag moves.
func cacheManifestDigest(ctx context.Context, repo domain.Repository, imageName string, asset domain.Asset, rt spi.Runtime) bool {
	digestPath := "manifests/sha256/" + asset.SHA256
	if _, err := rt.HeadAsset(ctx, repo, digestPath); err == nil {
		return true
	}
	current, body, err := rt.GetAsset(ctx, repo, asset.Path)
	if err != nil {
		return false
	}
	defer body.Close()
	_, err = rt.PutAsset(ctx, spi.PutAssetRequest{
		Repository:     repo,
		RelPath:        "manifests/sha256/" + current.SHA256,
		ContentType:    current.ContentType,
		Body:           body,
		Coordinate:     buildCoord(imageName, "sha256:"+current.SHA256),
		ExpectedSHA256: current.SHA256,
		IsProxyCache:   true,
	})
	return err == nil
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
			}
			if asset.SHA256 != "" {
				digest := "sha256:" + asset.SHA256
				headers.Set("Docker-Content-Digest", digest)
				headers.Set("ETag", fmt.Sprintf(`"%s"`, digest))
			}
		},
	}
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
		raw, err := spi.ReadProxyAsset(ctx, rt, target, fmt.Sprintf("v2/%s/tags/list", imageName), spi.ProxyCacheOptions{
			Mutable: true, ContentType: "application/json", MaxBytes: 4 << 20,
		})
		if err != nil {
			return
		}
		var resp struct {
			Tags []string `json:"tags"`
		}
		if json.Unmarshal(raw, &resp) == nil {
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
