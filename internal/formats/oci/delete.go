package oci

import (
	"context"
	"io"
	"slices"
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
		var otherManifests []domain.Asset
		var legacy *domain.Asset
		var masked, shared bool
		err := walkListingAssets(ctx, rt, repo.ID, "manifests/", func(asset domain.Asset) error {
			key, ok := parseManifestKey(asset.Path)
			switch {
			case !ok:
			case key.kind == deletedDigestSuffix:
				masked = masked || asset.Path == marker
			case asset.Path == global:
				legacy = &asset
			case key.image == image && (key.digest == digest || key.kind == tagManifestPrefix && asset.SHA256 == digest):
				paths = append(paths, asset.Path)
			case key.image != image && asset.SHA256 == digest:
				shared = true
			case key.image != image:
				otherManifests = append(otherManifests, asset)
			}
			return nil
		})
		if err != nil {
			return err
		}
		maskLegacy := false
		if legacy != nil && !masked {
			shared, err = legacyManifestShared(ctx, rt, repo, image, digest, *legacy, otherManifests, shared)
			if err != nil {
				return err
			}
			if shared {
				maskLegacy = true
				paths = append(paths, marker)
			} else {
				paths = append(paths, global)
			}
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
		return nil
	})
}

func legacyManifestShared(ctx context.Context, rt spi.Runtime, repo domain.Repository, image, digest string, legacy domain.Asset, others []domain.Asset, shared bool) (bool, error) {
	if shared {
		return true, nil
	}
	if legacy.ArtifactID != nil {
		catalog, ok := rt.(interface {
			GetAssetArtifact(context.Context, domain.Repository, domain.Asset) (domain.Artifact, error)
		})
		if !ok {
			return true, nil
		}
		artifact, err := catalog.GetAssetArtifact(ctx, repo, legacy)
		if domain.IsCode(err, domain.ErrCodeForbidden) || domain.IsCode(err, domain.ErrCodeUnauthorized) {
			return true, nil
		}
		if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
			return false, err
		}
		if err == nil && artifact.Name != "" && artifact.Name != image {
			return true, nil
		}
	}
	seen := make(map[string]bool)
	for _, asset := range others {
		if seen[asset.SHA256] {
			continue
		}
		seen[asset.SHA256] = true
		refs, complete, err := readManifestReferences(ctx, spi.RetentionInput{Open: func(ctx context.Context, asset domain.Asset) (io.ReadCloser, error) {
			_, body, err := rt.GetAsset(ctx, repo, asset.Path)
			return body, err
		}}, asset)
		if domain.IsCode(err, domain.ErrCodeForbidden) || domain.IsCode(err, domain.ErrCodeUnauthorized) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		if !complete || slices.Contains(refs.manifests, digest) {
			return true, nil
		}
	}
	return false, nil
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
