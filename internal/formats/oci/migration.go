package oci

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func namedManifestDigestPath(image, digest string) string {
	return "manifests/digests/" + image + "/sha256:" + digest
}

func (d *Driver) PlanMigrationAsset(remote spi.RemoteAsset) (spi.MigrationAssetPlan, error) {
	clean, _, err := d.ParsePath(remote.Path)
	if err != nil {
		return spi.MigrationAssetPlan{}, err
	}
	if rest, ok := strings.CutPrefix(clean, "v2/"); ok {
		route, err := parseV2Route(rest)
		if err != nil {
			return spi.MigrationAssetPlan{}, err
		}
		switch route.kind {
		case routeBlobs:
			digest, valid := parseSHA256Digest(route.ref)
			if !valid {
				return spi.MigrationAssetPlan{}, domain.InvalidInput("invalid OCI migration blob digest")
			}
			return spi.MigrationAssetPlan{TargetPath: "blobs/" + digest}, nil
		case routeManifests:
			if digest, valid := parseSHA256Digest(route.ref); valid {
				return spi.MigrationAssetPlan{TargetPath: namedManifestDigestPath(route.imageName, digest)}, nil
			}
			if !tagNameRe.MatchString(route.ref) {
				return spi.MigrationAssetPlan{}, domain.InvalidInput("invalid OCI migration manifest reference")
			}
			clean = "manifests/tags/" + route.imageName + "/" + route.ref
		case routeTagsList:
			return spi.MigrationAssetPlan{SkipGenerated: true}, nil
		default:
			return spi.MigrationAssetPlan{}, domain.InvalidInput("unsupported OCI migration route")
		}
	}
	plan := spi.MigrationAssetPlan{TargetPath: clean}
	if image, _, ok := migrationManifestReference(clean, "manifests/tags/"); ok {
		if digest, valid := parseSHA256Digest("sha256:" + remote.SHA256); valid {
			alias := namedManifestDigestPath(image, digest)
			plan.DerivedPaths = []string{alias, "manifests/sha256/" + digest}
			plan.DigestAliases = []string{alias}
		}
	}
	return plan, nil
}

func migrationManifestReference(clean, prefix string) (image, ref string, ok bool) {
	rest, exists := strings.CutPrefix(clean, prefix)
	if !exists {
		return "", "", false
	}
	if sep := strings.LastIndexByte(rest, '/'); sep > 0 {
		return rest[:sep], rest[sep+1:], true
	}
	return "", "", false
}

func (d *Driver) ImportAsset(ctx context.Context, rt spi.Runtime, repo domain.Repository, relPath, contentType string, body io.Reader, expectedSHA256 string) (domain.Asset, error) {
	plan, err := d.PlanMigrationAsset(spi.RemoteAsset{Path: relPath})
	if err != nil {
		return domain.Asset{}, err
	}
	if plan.SkipGenerated {
		return domain.Asset{}, domain.InvalidInput("cannot import generated OCI metadata")
	}
	req := spi.PutAssetRequest{
		Repository: repo, RelPath: plan.TargetPath, ContentType: contentType, Body: body, ExpectedSHA256: expectedSHA256,
	}
	if !strings.HasPrefix(plan.TargetPath, "manifests/") {
		if req.ContentType == "" {
			req.ContentType = "application/octet-stream"
		}
		if blobDigest, ok := strings.CutPrefix(plan.TargetPath, "blobs/"); ok && sha256HexRe.MatchString(blobDigest) {
			if expectedSHA256 != "" && !strings.EqualFold(expectedSHA256, blobDigest) {
				return domain.Asset{}, domain.ChecksumMismatch("OCI blob digest does not match the source checksum")
			}
			req.ExpectedSHA256 = blobDigest
		}
		return rt.PutAsset(ctx, req)
	}

	const maxManifestBytes = 16 << 20
	raw, err := io.ReadAll(io.LimitReader(body, maxManifestBytes+1))
	if err != nil {
		return domain.Asset{}, err
	}
	var doc struct {
		MediaType string `json:"mediaType"`
	}
	if len(raw) > maxManifestBytes || json.Unmarshal(raw, &doc) != nil {
		return domain.Asset{}, domain.InvalidInput("invalid or oversized OCI manifest")
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(raw))
	if expectedSHA256 != "" && !strings.EqualFold(expectedSHA256, digest) {
		return domain.Asset{}, domain.ChecksumMismatch("OCI manifest source checksum mismatch")
	}
	switch {
	case doc.MediaType != "":
		req.ContentType = doc.MediaType
	case !strings.HasPrefix(contentType, "application/vnd."):
		req.ContentType = "application/vnd.oci.image.manifest.v1+json"
	}
	req.ExpectedSHA256 = digest
	req.Body = bytes.NewReader(raw)

	if image, tag, ok := migrationManifestReference(plan.TargetPath, "manifests/tags/"); ok {
		alias := req
		alias.RelPath = namedManifestDigestPath(image, digest)
		alias.Coordinate = buildCoord(image, "sha256:"+digest)
		alias.Body = bytes.NewReader(raw)
		if _, err := rt.PutAsset(ctx, alias); err != nil {
			return domain.Asset{}, err
		}
		req.Coordinate = buildCoord(image, tag)
	} else if image, ref, ok := migrationManifestReference(plan.TargetPath, "manifests/digests/"); ok {
		if want, valid := parseSHA256Digest(ref); !valid || want != digest {
			return domain.Asset{}, domain.ChecksumMismatch("OCI manifest digest path mismatch")
		}
		req.Coordinate = buildCoord(image, ref)
	} else if legacy, ok := strings.CutPrefix(plan.TargetPath, "manifests/sha256/"); ok && !strings.EqualFold(legacy, digest) {
		return domain.Asset{}, domain.ChecksumMismatch("OCI manifest digest path mismatch")
	}
	return rt.PutAsset(ctx, req)
}
