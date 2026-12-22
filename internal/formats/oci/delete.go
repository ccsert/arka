package oci

import (
	"context"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func deleteManifestDigest(ctx context.Context, rt spi.Runtime, repo domain.Repository, principal domain.Principal, image, digest string) error {
	publisher, ok := rt.(domain.Publisher)
	if !ok {
		return domain.InvalidState("atomic OCI manifest deletion is unavailable")
	}
	return publisher.WithPublication(ctx, repo.ID, func(ctx context.Context) error {
		global := globalManifestPrefix + digest
		marker := namedManifestDigestPath(image, digest) + deletedDigestSuffix
		var paths []string
		var legacy, masked bool
		err := walkListingAssets(ctx, rt, repo.ID, "manifests/", func(asset domain.Asset) error {
			key, ok := parseManifestKey(asset.Path)
			switch {
			case !ok:
			case key.kind == deletedDigestSuffix:
				masked = masked || asset.Path == marker
			case asset.Path == global:
				legacy = true
			case key.image == image && (key.digest == digest || key.kind == tagManifestPrefix && asset.SHA256 == digest):
				paths = append(paths, asset.Path)
			}
			return nil
		})
		if err != nil {
			return err
		}
		// Historical global keys were served under arbitrary image names. Asset
		// coordinates alone cannot prove nobody else used this fallback.
		maskLegacy := legacy && !masked
		if maskLegacy {
			paths = append(paths, marker)
		}
		if len(paths) == 0 {
			return domain.NotFound("manifest unknown")
		}
		for _, path := range paths {
			if err := rt.Authorize(spi.ProtocolAssetContext(ctx, rt, repo, path), principal, repo, domain.PermWrite); err != nil {
				return err
			}
		}
		for _, path := range paths {
			if maskLegacy && path == marker {
				_, err := rt.PutAsset(ctx, spi.PutAssetRequest{
					Repository: repo, RelPath: marker, Body: strings.NewReader(""),
				})
				if err != nil {
					return err
				}
			} else if err := rt.DeleteAsset(ctx, repo, path); err != nil {
				return err
			}
		}
		return deleteReferrerEntries(spi.WithAssetMutationSource(ctx, repo.ID, paths[0]), rt, repo, image, digest)
	})
}

func clearDigestDeletion(ctx context.Context, rt spi.Runtime, repo domain.Repository, image, digest string) error {
	deleted, err := hasDigestDeletion(ctx, rt, repo, image, digest)
	if err != nil || !deleted {
		return err
	}
	return rt.DeleteAsset(ctx, repo, namedManifestDigestPath(image, digest)+deletedDigestSuffix)
}

func hasDigestDeletion(ctx context.Context, rt spi.Runtime, repo domain.Repository, image, digest string) (bool, error) {
	marker := namedManifestDigestPath(image, digest) + deletedDigestSuffix
	found := false
	err := walkListingAssets(ctx, rt, repo.ID, marker, func(asset domain.Asset) error {
		found = found || asset.Path == marker
		return nil
	})
	return found, err
}

// NamedReferencePath returns only a mutable tag path, never a digest or blob key.
func (*Driver) NamedReferencePath(name, ref string) (string, bool) {
	if !imageNameRe.MatchString(name) {
		return "", false
	}
	path, ok := manifestAssetPath(name, ref)
	return path, ok && strings.HasPrefix(path, tagManifestPrefix)
}
